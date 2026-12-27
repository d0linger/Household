package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"household/internal/audit"
	"household/internal/store"
	"household/internal/value"

	"github.com/jackc/pgx/v5"
)

var receiptDate = regexp.MustCompile(`\b([0-3][0-9])[./]([01][0-9])[./]((?:20)?[0-9]{2})\b`)
var receiptTotal = regexp.MustCompile(`(?im)(?:summe|gesamt|total|betrag)\s*[:=]?\s*(?:EUR|€)?\s*([0-9]{1,8}[,.][0-9]{2})`)
var receiptQuantity = regexp.MustCompile(`(?im)([0-9]{1,5}[,.][0-9]{1,3})\s*(?:liter|l|kg)\b`)

// ProposeCapture is intentionally conservative. OCR text is untrusted source data.
func ProposeCapture(module, text string) store.Record {
	out := store.Record{}
	lines := strings.Split(strings.TrimSpace(text), "\n")
	title := ""
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line != "" {
			title = line
			break
		}
	}
	if len([]rune(title)) > 100 {
		title = string([]rune(title)[:100])
	}
	if module == "recipes" || module == "documents" {
		out["title"] = title
	}
	if module == "expenses" {
		out["description"] = title
	}
	if module == "fuel" {
		out["station"] = title
	}
	if module == "fuel" || module == "expenses" {
		if parts := receiptDate.FindStringSubmatch(text); parts != nil {
			year := parts[3]
			if len(year) == 2 {
				year = "20" + year
			}
			date := year + "-" + parts[2] + "-" + parts[1]
			if value.Date(date) {
				out["occurred_on"] = date
			}
		}
		if parts := receiptTotal.FindStringSubmatch(text); parts != nil {
			if _, err := value.Minor(parts[1]); err == nil {
				field := "amount_minor"
				if module == "fuel" {
					field = "total_minor"
				}
				out[field] = parts[1]
			}
		}
	}
	if module == "fuel" {
		if parts := receiptQuantity.FindStringSubmatch(text); parts != nil {
			out["quantity"] = parts[1]
		}
		if strings.Contains(strings.ToLower(text), "diesel") {
			out["fuel_type"] = "diesel"
		}
	}
	return out
}

type cappedOutput struct{ buffer bytes.Buffer }

func (b *cappedOutput) Write(p []byte) (int, error) {
	if len(p) > 1<<20-b.buffer.Len() {
		return 0, errors.New("OCR output too large")
	}
	return b.buffer.Write(p)
}

func (b *cappedOutput) String() string { return b.buffer.String() }
func (w *Worker) capture(ctx context.Context, job, lease string) error {
	ctx = audit.WithSystem(ctx, "worker")
	if !w.Cfg.OCREnabled {
		tx, err := audit.Begin(ctx, w.Pool)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err = tx.Exec(ctx, "SELECT id FROM core.households FOR SHARE"); err != nil {
			return err
		}
		var captureID string
		err = tx.QueryRow(ctx, `SELECT c.id FROM core.capture_jobs c JOIN core.jobs j ON c.id::text=j.payload->>'capture_id'
 WHERE j.id=$1 AND j.lease_token=$2 AND j.state='running' AND j.lease_until>now() AND c.state='extracting' FOR UPDATE OF c`, job, lease).Scan(&captureID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if captureID != "" {
			if err = store.CheckFinanceArtifactJob(ctx, tx, job, lease); err != nil {
				// Release this transaction's locks before retiring on another connection.
				_ = tx.Rollback(ctx)
				return w.retireObsoleteSourceJob(ctx, job, lease, err)
			}
			operation, prepareErr := store.PrepareFinanceArtifactJob(ctx, tx, job, lease, "capture", captureID)
			if prepareErr != nil {
				return prepareErr
			}
			if _, err = tx.Exec(ctx, `UPDATE core.capture_jobs SET state='review',source_text='Lokale Texterkennung ist deaktiviert. Werte bitte manuell prüfen.' WHERE id=$1`, captureID); err != nil {
				return err
			}
			if err = store.CompleteFinanceArtifactJob(ctx, tx, operation); err != nil {
				return err
			}
		}
		var module string
		err = tx.QueryRow(ctx, `UPDATE core.jobs j SET state='paused',lease_until=NULL,lease_token=NULL
			FROM core.module_states m WHERE j.id=$1 AND j.lease_token=$2 AND j.state='running' AND j.lease_until>now()
			AND m.household_id=j.household_id AND m.module_id=j.module_id AND m.state='enabled' AND m.data_generation=j.module_generation
			RETURNING j.module_id`, job, lease).Scan(&module)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err = reviewCaptures(ctx, tx, &job, "paused", "Lokale Texterkennung ist deaktiviert. Werte bitte manuell prüfen.", module == "fuel"); err != nil {
			return err
		}
		if module == "fuel" && w.fuelHeld() {
			// The Fuel contract verdict was withdrawn after the claim: publish
			// nothing, as after recognition below. This is the only read of
			// the verdict on this path, so the job and its capture are kept or
			// rolled back together.
			return nil
		}
		return tx.Commit(ctx)
	}
	var capture, key, mid, hid string
	var generation int64
	err := w.Pool.QueryRow(ctx, "SELECT j.payload->>'capture_id',j.payload->>'storage_key',j.module_id,j.household_id,j.module_generation FROM core.jobs j WHERE j.id=$1 AND j.lease_token=$2", job, lease).Scan(&capture, &key, &mid, &hid, &generation)
	if err != nil {
		return err
	}
	if !value.ValidUUID(key) || !value.ValidUUID(capture) {
		return errors.New("invalid capture job")
	}
	if err = w.financeArtifactPreflight(ctx, job, lease); err != nil {
		return w.retireObsoleteSourceJob(ctx, job, lease, err)
	}
	root, err := os.OpenRoot(w.Cfg.UploadDir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	file, err := openSourceFile(root, key)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	ocrCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ocrCtx, "/usr/bin/tesseract", "stdin", "stdout", "-l", "deu+eng", "--psm", "6")
	cmd.WaitDelay = time.Second
	cmd.Stdin = file
	var output cappedOutput
	cmd.Stdout = &output
	cmd.Stderr = &cappedOutput{}
	ocrErr := cmd.Run()
	text := strings.ToValidUTF8(output.String(), "")
	if len([]rune(text)) > 20000 {
		text = string([]rune(text)[:20000])
	}
	proposal := ProposeCapture(mid, text)
	if ocrErr != nil {
		proposal = store.Record{}
		text = store.CaptureRecognitionFailedText
	}
	raw, err := json.Marshal(proposal)
	if err != nil {
		return err
	}
	tx, err := audit.Begin(ctx, w.Pool)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = tx.Exec(ctx, "SELECT id FROM core.households WHERE id=$1 FOR SHARE", hid); err != nil {
		return err
	}
	var active bool
	err = tx.QueryRow(ctx, "SELECT true FROM core.jobs j JOIN core.module_states m ON m.household_id=j.household_id AND m.module_id=j.module_id WHERE j.id=$1 AND j.lease_token=$2 AND j.lease_until>now() AND m.state='enabled' AND m.data_generation=$3 FOR UPDATE OF j FOR SHARE OF m", job, lease, generation).Scan(&active)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err = store.CheckFinanceArtifactJob(ctx, tx, job, lease); err != nil {
		// Release the job row lock before retiring on another connection.
		_ = tx.Rollback(ctx)
		return w.retireObsoleteSourceJob(ctx, job, lease, err)
	}
	operation, err := store.PrepareFinanceArtifactJob(ctx, tx, job, lease, "capture", capture)
	if err != nil {
		return err
	}
	// Only recognizer output carries a confidence; the failure message in
	// source_text must not pass for recognized text when it is reused.
	if _, err = tx.Exec(ctx, "UPDATE core.capture_jobs SET extracted_values=$2,source_text=$3,confidence=CASE WHEN $4::boolean THEN '{\"requires_review\":true}'::jsonb END,state='review' WHERE id=$1 AND state='extracting'", capture, raw, text, ocrErr == nil); err != nil {
		return err
	}
	if err = store.CompleteFinanceArtifactJob(ctx, tx, operation); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "UPDATE core.jobs SET state='done',finished_at=now(),lease_until=NULL,lease_token=NULL WHERE id=$1 AND lease_token=$2", job, lease); err != nil {
		return err
	}
	if mid == "fuel" && w.fuelHeld() {
		// The Fuel contract verdict was withdrawn while recognition ran or the
		// proposal was prepared, which includes waiting for the household
		// lock: the deferred rollback publishes nothing. The job keeps its
		// lease until it runs out after 60 seconds; a later claim with a
		// current pass runs it again as another of its five attempts, and a
		// job whose attempts are used up ends through the existing expiry.
		return nil
	}
	return tx.Commit(ctx)
}

// files retires tombstoned files, then scans for unreferenced ones. A
// tombstone that cannot be retired does not hold back the scan.
func (w *Worker) files(ctx context.Context) error {
	ctx = audit.WithSystem(ctx, "worker")
	if err := os.MkdirAll(w.Cfg.UploadDir, 0750); err != nil {
		return err
	}
	root, err := os.OpenRoot(w.Cfg.UploadDir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return errors.Join(w.retireFiles(ctx, root), w.sweepOrphans(ctx, root))
}

// retireFiles removes the files of due tombstones with their metadata. A
// tombstone that cannot be retired is put back for an hour, so it neither
// rolls back the others nor stays at the front of the queue.
func (w *Worker) retireFiles(ctx context.Context, root *os.Root) error {
	tx, err := audit.Begin(ctx, w.Pool)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if free, lockErr := outsideBackupWork(ctx, tx); lockErr != nil || !free {
		return lockErr
	}
	if _, err = tx.Exec(ctx, "SELECT id FROM core.households FOR SHARE"); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, "SELECT storage_key,attachment_id FROM core.file_deletions WHERE available_at<=now() ORDER BY available_at LIMIT 20 FOR UPDATE SKIP LOCKED")
	if err != nil {
		return err
	}
	type item struct{ key, id string }
	items := []item{}
	for rows.Next() {
		var x item
		if err = rows.Scan(&x.key, &x.id); err != nil {
			rows.Close()
			return err
		}
		items = append(items, x)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	var failed []string
	var failures error
	for _, x := range items {
		if err = retireFile(ctx, tx, root, x.key, x.id); err != nil {
			failed = append(failed, x.key)
			failures = errors.Join(failures, fmt.Errorf("file tombstone %q: %w", x.key, err))
		}
	}
	// Put failed tombstones back only after the others: the audit rules let
	// the worker delete an attachment row only while its file's tombstone is
	// due.
	if len(failed) > 0 {
		if _, err = tx.Exec(ctx, "UPDATE core.file_deletions SET available_at=now()+interval '1 hour' WHERE storage_key=ANY($1)", failed); err != nil {
			return errors.Join(failures, err)
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return errors.Join(failures, err)
	}
	return failures
}

// retireFile removes one tombstoned file and its metadata in a savepoint, so
// a failure leaves the rest of the batch to go on.
func retireFile(ctx context.Context, tx pgx.Tx, root *os.Root, key, id string) error {
	if !value.ValidUUID(key) {
		return errors.New("invalid file tombstone")
	}
	nested, err := tx.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = nested.Rollback(ctx) }()
	var retired bool
	err = nested.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM core.attachments a WHERE a.id=$1 AND a.state IN('purged','orphaned')
 AND(a.storage_key=$2 OR EXISTS(SELECT 1 FROM core.attachment_derivatives d WHERE d.attachment_id=a.id AND d.storage_key=$2)))
 OR(NOT EXISTS(SELECT 1 FROM core.attachments WHERE id=$1)
 AND NOT EXISTS(SELECT 1 FROM core.attachments WHERE storage_key=$2)
 AND NOT EXISTS(SELECT 1 FROM core.attachment_derivatives WHERE storage_key=$2))`, id, key).Scan(&retired)
	if err != nil {
		return err
	}
	if !retired {
		return errors.New("file deletion source is still referenced or not retired")
	}
	err = root.Remove(key)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if _, err = nested.Exec(ctx, "DELETE FROM core.capture_jobs WHERE source_attachment_id=$1", id); err != nil {
		return err
	}
	if _, err = nested.Exec(ctx, "DELETE FROM core.attachment_derivatives WHERE attachment_id=$1", id); err != nil {
		return err
	}
	if _, err = nested.Exec(ctx, "DELETE FROM core.attachments WHERE id=$1 AND state IN('purged','orphaned')", id); err != nil {
		return err
	}
	if _, err = nested.Exec(ctx, "DELETE FROM core.file_deletions WHERE storage_key=$1", key); err != nil {
		return err
	}
	return nested.Commit(ctx)
}

// sweepOrphans removes unreferenced files and stale document work
// directories, a bounded batch of directory entries per call.
func (w *Worker) sweepOrphans(ctx context.Context, root *os.Root) error {
	// A crash between file fsync and metadata commit can leave an unreferenced blob.
	entries, err := w.scan.next(root)
	if err != nil {
		return err
	}
	// Blobs are looked up and removed in one transaction that holds the
	// repository lock shared; it begins with the first blob old enough. While
	// backup work runs, the rest of the batch is kept for the next tick.
	var tx pgx.Tx
	defer func() {
		if tx != nil {
			end, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_ = tx.Rollback(end)
		}
	}()
	// The scan has read these entries; it returns to them only on its next
	// pass through the directory. An entry that cannot be removed therefore
	// must not hold back the ones after it: its failure is reported once the
	// batch is done.
	var failures error
	for i, entry := range entries {
		if err := ctx.Err(); err != nil {
			return errors.Join(failures, err)
		}
		if entry.IsDir() {
			// A worker that stopped during a document job leaves the job's
			// tool work directory behind.
			failures = errors.Join(failures, removeStaleDocumentWork(root, entry, time.Now()))
			continue
		}
		if !value.ValidUUID(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil || time.Since(info.ModTime()) < 24*time.Hour {
			continue
		}
		if tx == nil {
			begun, beginErr := w.Pool.Begin(ctx)
			if beginErr != nil {
				return errors.Join(failures, beginErr)
			}
			tx = begun
			if free, lockErr := outsideBackupWork(ctx, tx); lockErr != nil || !free {
				w.scan.keep(entries[i:])
				return errors.Join(failures, lockErr)
			}
		}
		var known bool
		if err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM core.attachments WHERE storage_key=$1 UNION ALL SELECT 1 FROM core.attachment_derivatives WHERE storage_key=$1)", entry.Name()).Scan(&known); err != nil {
			// The lookup does not depend on the entry, so the next ones would
			// fail as well.
			return errors.Join(failures, err)
		}
		if !known {
			if err = root.Remove(entry.Name()); err != nil && !errors.Is(err, os.ErrNotExist) {
				failures = errors.Join(failures, err)
			}
		}
	}
	return failures
}

// documentWorkPrefix starts the names of the work directories that
// document.Extract and document.Assemble create in the upload directory with
// os.MkdirTemp, which appends decimal digits.
const documentWorkPrefix = "document-work-"

// staleDocumentWorkAge is how long a document work directory may stay
// unchanged. Its tools run for at most a minute and the directory is removed
// when they end, so one this old was left by a process that stopped during a
// job.
const staleDocumentWorkAge = 6 * time.Hour

// removeStaleDocumentWork removes entry with its contents when it is a
// document work directory that has not changed for staleDocumentWorkAge.
// Every other entry, a symbolic link included, is left alone.
func removeStaleDocumentWork(root *os.Root, entry fs.DirEntry, now time.Time) error {
	digits, ok := strings.CutPrefix(entry.Name(), documentWorkPrefix)
	if !ok || digits == "" || len(digits) > 20 || strings.Trim(digits, "0123456789") != "" || !entry.IsDir() {
		return nil
	}
	info, err := entry.Info()
	if err != nil || !info.IsDir() || now.Sub(info.ModTime()) < staleDocumentWorkAge {
		// Like a blob, an entry that is gone or unreadable now is looked at
		// again on the next pass.
		return nil
	}
	return root.RemoveAll(entry.Name())
}
