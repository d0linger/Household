package worker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"household/internal/audit"
	"household/internal/auth"
	"household/internal/documentinput"
	"household/internal/store"
	"household/internal/value"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func (w *Worker) scheduleDocumentInputs(ctx context.Context) error {
	_, err := audit.Exec(ctx, w.Pool, `INSERT INTO core.jobs(household_id,module_id,module_generation,kind,payload,dedupe_key)
 SELECT s.household_id,'documents',s.module_generation,'document_input',jsonb_build_object('source_id',s.id,'source_version',s.version),
 'document-input/'||s.id::text||'/'||s.version::text||'/'||to_char(clock_timestamp(),'YYYY-MM-DD-HH24-MI')
 FROM documents.integration_sources s JOIN core.module_states m ON m.household_id=s.household_id AND m.module_id='documents'
 JOIN core.memberships member ON member.household_id=s.household_id AND member.user_id=s.approved_by JOIN core.users u ON u.id=member.user_id
 WHERE s.enabled AND m.state='enabled' AND m.data_generation=s.module_generation AND s.next_poll_at<=clock_timestamp()
 AND member.role='admin' AND member.inactive_at IS NULL AND u.disabled_at IS NULL AND NOT u.must_change_password
 AND(s.adapter='watch' AND $1 OR s.adapter='imap' AND $2 OR s.adapter='paperless' AND $3)
 AND NOT EXISTS(SELECT 1 FROM core.jobs j WHERE j.household_id=s.household_id AND j.kind='document_input' AND j.state IN('pending','running') AND j.payload->>'source_id'=s.id::text)
 ORDER BY s.household_id,s.id LIMIT 3 ON CONFLICT(dedupe_key) DO NOTHING`, w.Cfg.DocumentInputs.Available("watch"), w.Cfg.DocumentInputs.Available("imap"), w.Cfg.DocumentInputs.Available("paperless"))
	return err
}

// documentInputStoreTime is the least time that the store of a Paperless poll
// gets after the poll: with the poll's 48 seconds it stays within the job's
// 60-second lease, which the store's transaction checks, and leaves the
// cleanup of a failed job its time.
const documentInputStoreTime = 6 * time.Second

func (w *Worker) documentInput(ctx context.Context, job, lease string) (jobErr error) {
	parent := audit.WithSystem(ctx, "worker")
	ctx, cancel := context.WithTimeout(parent, 48*time.Second)
	defer cancel()
	var source, household, adapter, actor string
	var generation, version int64
	var raw []byte
	err := w.Pool.QueryRow(ctx, `SELECT s.id,s.household_id,s.adapter,s.approved_by,s.module_generation,s.version,s.cursor FROM documents.integration_sources s
 JOIN core.jobs j ON j.payload->>'source_id'=s.id::text AND (j.payload->>'source_version')::bigint=s.version
 JOIN core.module_states m ON m.household_id=s.household_id AND m.module_id='documents'
 JOIN core.memberships member ON member.household_id=s.household_id AND member.user_id=s.approved_by JOIN core.users u ON u.id=member.user_id
 WHERE j.id=$1 AND j.lease_token=$2 AND j.state='running' AND j.lease_until>clock_timestamp() AND s.enabled
 AND m.state='enabled' AND m.data_generation=s.module_generation AND j.module_generation=s.module_generation
 AND member.role='admin' AND member.inactive_at IS NULL AND u.disabled_at IS NULL AND NOT u.must_change_password`, job, lease).Scan(&source, &household, &adapter, &actor, &generation, &version, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return w.retireDocumentJob(ctx, job, lease, "authorization_changed")
	}
	if err != nil {
		return err
	}
	var cursor documentinput.Cursor
	if json.Unmarshal(raw, &cursor) != nil {
		return errors.New("invalid document source cursor")
	}
	defer func() {
		if jobErr != nil {
			cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer stop()
			_, _ = audit.Exec(cleanup, w.Pool, `UPDATE documents.integration_sources SET status_code='input_failed',failures=least(failures+1,1000),next_poll_at=clock_timestamp()+interval '60 seconds' WHERE id=$1 AND version=$2 AND enabled`, source, version)
		}
	}()
	var candidates []documentinput.Candidate
	next := cursor
	if !w.Cfg.DocumentInputs.Available(adapter) {
		// This worker's configuration no longer offers the adapter (it changed
		// after the poll was scheduled). End the job now: returning without a
		// result kept it running until its lease ran out and then retried it.
		// The scheduler enqueues only adapters that are available again.
		return w.retireDocumentJob(ctx, job, lease, "adapter_unavailable")
	}
	switch adapter {
	case "watch":
		candidates, next, err = documentinput.Watch(ctx, w.Cfg.DocumentInputs.WatchDir, cursor)
	case "imap":
		candidates, next, err = documentinput.IMAP(ctx, w.Cfg.DocumentInputs, cursor)
	case "paperless":
		candidates, next, err = documentinput.Paperless(ctx, w.Cfg.DocumentInputs, cursor, func(keys []string) (map[string]bool, error) {
			return w.importedDocumentKeys(ctx, source, keys)
		})
	}
	if parent.Err() != nil {
		return parent.Err()
	}
	if adapter == "paperless" {
		// A Paperless poll returns what it completed, with its cursor, also
		// when a look-up of the source's imports ran into the poll's
		// deadline: as a partial poll, or as a failure that hands on the
		// turn of its two passes. Its store therefore gets the rest of the
		// poll's time and at least documentInputStoreTime, instead of ending
		// with the poll's time.
		storeUntil, _ := ctx.Deadline()
		if least := time.Now().Add(documentInputStoreTime); storeUntil.Before(least) {
			storeUntil = least
		}
		var stop context.CancelFunc
		ctx, stop = context.WithDeadline(parent, storeUntil)
		defer stop()
	} else if ctx.Err() != nil {
		return ctx.Err()
	}
	tx, e := audit.Begin(ctx, w.Pool)
	if e != nil {
		return e
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, e = tx.Exec(ctx, `SELECT id FROM core.households WHERE id=$1 FOR SHARE`, household); e != nil {
		return e
	}
	if _, e = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('household/documents/'||$1::text,0))", household); e != nil {
		return e
	}
	var valid bool
	e = tx.QueryRow(ctx, `SELECT true FROM documents.integration_sources s JOIN core.jobs j ON j.payload->>'source_id'=s.id::text
 JOIN core.module_states m ON m.household_id=s.household_id AND m.module_id='documents'
 JOIN core.memberships member ON member.household_id=s.household_id AND member.user_id=s.approved_by JOIN core.users u ON u.id=member.user_id
 WHERE s.id=$1 AND s.version=$2 AND s.enabled AND j.id=$3 AND j.lease_token=$4 AND j.state='running' AND j.lease_until>clock_timestamp()
 AND m.state='enabled' AND m.data_generation=s.module_generation AND member.role='admin' AND member.inactive_at IS NULL AND u.disabled_at IS NULL AND NOT u.must_change_password
 FOR UPDATE OF s,j FOR SHARE OF m,member,u`, source, version, job, lease).Scan(&valid)
	if errors.Is(e, pgx.ErrNoRows) {
		return nil
	}
	if e != nil {
		return e
	}
	// A poll that failed after it completed work returns that work with a
	// PartialError, as does a poll whose only failure fails no poll, such as
	// a Paperless document listed without a revision: it is stored like a
	// poll that succeeded, and the failure is recorded, without the growing
	// delay of a failed poll.
	var partial *documentinput.PartialError
	if err != nil && !errors.As(err, &partial) {
		if adapter == "paperless" {
			// A failed poll keeps its cursor, except that a Paperless poll
			// hands on the turn of its two passes: the cursor it returns is
			// the one it started from with the turn handed on, so that a
			// failure that used up the poll in one pass cannot keep the other
			// from going first.
			cursorBytes, _ := json.Marshal(next)
			_, e = tx.Exec(ctx, `UPDATE documents.integration_sources SET cursor=$2,status_code='input_failed',failures=least(failures+1,1000),next_poll_at=clock_timestamp()+make_interval(secs=>least(3600,60*(failures+1))) WHERE id=$1`, source, cursorBytes)
		} else {
			_, e = tx.Exec(ctx, `UPDATE documents.integration_sources SET status_code='input_failed',failures=least(failures+1,1000),next_poll_at=clock_timestamp()+make_interval(secs=>least(3600,60*(failures+1))) WHERE id=$1`, source)
		}
	} else {
		if _, e = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", "upload-quota/"+household); e != nil {
			return e
		}
		root, openErr := os.OpenRoot(w.Cfg.UploadDir)
		if openErr != nil {
			return openErr
		}
		defer func() { _ = root.Close() }()
		written := []string{}
		// The originals stay once the rows that refer to them may be committed.
		keep := false
		defer func() {
			if !keep {
				for _, key := range written {
					_ = root.Remove(key)
				}
			}
		}()
		// refused counts the Paperless originals that the storage quota had no
		// room for. The candidates take the room in the order the input returns
		// them: a Paperless poll returns its originals in the order of their
		// download, so the pass that went first gets scarce room first.
		refused := 0
		for _, candidate := range candidates {
			// Permanent per-item failures are recorded and skipped so the cursor
			// moves past them. A Paperless original that the storage quota has
			// no room for is skipped without a record and left for a later
			// poll; other transient failures roll back the whole batch.
			reason := candidate.Rejected
			media := ""
			if reason == "" {
				var inputErr error
				if media, inputErr = documentInputMedia(candidate.Bytes); inputErr != nil {
					reason = inputErr.Error()
				}
			}
			if reason == "" && (len(candidate.Key) == 0 || len(candidate.Key) > 300) {
				reason = "document input identity exceeds limit"
			}
			// The identity is stored verbatim (import receipt, watch cursor), so text
			// PostgreSQL rejects skips this item instead of rolling back the batch.
			// Names are cleaned below and never reject an item.
			if reason == "" && (!utf8.ValidString(candidate.Key) || strings.IndexByte(candidate.Key, 0) >= 0) {
				reason = "document input identity is not valid text"
			}
			if reason != "" {
				if w.Log != nil {
					w.Log.Warn("document input item rejected", "source_id", source, "reason", reason)
				}
				if adapter == "paperless" && candidate.Rejected == "" {
					// Its sweep would download it again on every pass. The adapter
					// records the items it rejects itself.
					next.RejectPaperless(candidate.Key)
				}
				continue
			}
			sum := sha256.Sum256(candidate.Bytes)
			duplicate := false
			if adapter == "paperless" {
				// The same original under this document id, imported from this
				// or another instance, at an earlier revision of the document or
				// by an image whose receipts named no instance: a receipt for
				// this key counts it as imported from now on, so the sweep does
				// not download it again.
				var document string
				switch lookupErr := tx.QueryRow(ctx, `SELECT document_id FROM documents.import_receipts WHERE source_id=$1 AND content_sha256=$2 AND split_part(remote_key,'/',1)=$3 ORDER BY imported_at,id LIMIT 1`, source, sum[:], documentinput.PaperlessDocumentKey(candidate.Key)).Scan(&document); {
				case lookupErr == nil:
					duplicate = true
					if _, e = tx.Exec(ctx, `INSERT INTO documents.import_receipts(household_id,source_id,remote_key,content_sha256,document_id) VALUES($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`, household, source, candidate.Key, sum[:], document); e != nil {
						return e
					}
				case !errors.Is(lookupErr, pgx.ErrNoRows):
					return lookupErr
				}
			} else if e = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM documents.import_receipts WHERE source_id=$1 AND remote_key=$2 AND content_sha256=$3)`, source, candidate.Key, sum[:]).Scan(&duplicate); e != nil {
				return e
			}
			if duplicate {
				continue
			}
			var used int64
			if e = tx.QueryRow(ctx, store.UploadQuotaUsedQuery, household).Scan(&used); e != nil {
				return e
			}
			if used+int64(len(candidate.Bytes)) > w.Cfg.UploadQuota {
				if adapter != "paperless" {
					// The watch and IMAP cursors cannot leave one item behind
					// and move on: the whole batch waits for a later poll.
					return errors.New("document input storage quota reached")
				}
				// Neither a receipt nor a remembered verdict, and the sweep
				// stays on a page that lists it, so a later poll downloads it
				// again; the originals that fit are still stored.
				if w.Log != nil {
					w.Log.Warn("document input item left for a later poll", "source_id", source, "reason", "document input storage quota reached")
				}
				next.RetryPaperless(candidate.Key)
				refused++
				continue
			}
			key, writeErr := writeDocumentResult(root, candidate.Bytes)
			if writeErr != nil {
				return writeErr
			}
			written = append(written, key)
			rid, aid := value.UUID(), value.UUID()
			name := documentinput.DisplayName(candidate.Name)
			_, e = tx.Exec(ctx, `INSERT INTO documents.documents(id,household_id,title,created_by) VALUES($1,$2,$3,$4)`, rid, household, name, actor)
			if e != nil {
				return e
			}
			_, e = tx.Exec(ctx, `INSERT INTO core.attachments(id,household_id,module_id,module_generation,resource_type,resource_id,storage_key,original_name,media_type,size_bytes,sha256,uploaded_by) VALUES($1,$2,'documents',$3,'documents',$4,$5,$6,$7,$8,$9,$10)`, aid, household, generation, rid, key, name, media, len(candidate.Bytes), sum[:], actor)
			if e != nil {
				return e
			}
			_, e = store.RegisterDocumentOriginal(ctx, tx, auth.Identity{HouseholdID: household, UserID: actor}, rid, aid, adapter, generation, true)
			if e != nil {
				return e
			}
			_, e = tx.Exec(ctx, `INSERT INTO documents.import_receipts(household_id,source_id,remote_key,content_sha256,document_id) VALUES($1,$2,$3,$4,$5)`, household, source, candidate.Key, sum[:], rid)
			if e != nil {
				return e
			}
			if adapter == "paperless" {
				// A receipt by the document id alone, as images before receipts
				// named their instance look for it, so one rolled back to does not
				// import the document again.
				_, e = tx.Exec(ctx, `INSERT INTO documents.import_receipts(household_id,source_id,remote_key,content_sha256,document_id) VALUES($1,$2,$3,$4,$5)`, household, source, documentinput.PaperlessDocumentKey(candidate.Key), sum[:], rid)
				if e != nil {
					return e
				}
			}
			if media != "application/pdf" {
				// The origin keeps automatic intake out of the approver's manual upload budget.
				payload, _ := json.Marshal(store.Record{"attachment_id": aid, "storage_key": key, "origin": "document_input"})
				_, e = tx.Exec(ctx, `INSERT INTO core.jobs(household_id,module_id,module_generation,kind,payload,dedupe_key) VALUES($1,'documents',$2,'thumbnail',$3,$4)`, household, generation, payload, "thumbnail/"+aid)
				if e != nil {
					return e
				}
			}
		}
		cursorBytes, _ := json.Marshal(next)
		var tag pgconn.CommandTag
		var finishErr error
		if partial == nil && refused == 0 {
			if _, e = tx.Exec(ctx, `UPDATE documents.integration_sources SET cursor=$2,status_code='ready',failures=0,next_poll_at=clock_timestamp()+interval '60 seconds' WHERE id=$1`, source, cursorBytes); e != nil {
				return e
			}
			tag, finishErr = tx.Exec(ctx, `UPDATE core.jobs SET state='done',finished_at=clock_timestamp(),lease_token=NULL,lease_until=NULL WHERE id=$1 AND lease_token=$2 AND lease_until>clock_timestamp()`, job, lease)
		} else {
			// The cursor goes past the stored work and the failure counts, in
			// one update so that the source does not pass through ready. A
			// poll that made progress comes again after the usual minute: the
			// growing delay of a failed poll would let a repeatable failure of
			// one part, such as one of the newest Paperless originals, slow
			// down the rest. A poll that the storage quota refused every
			// original of, and whose sweep stayed on its page, made none: it
			// waits that delay like a failed poll, instead of downloading the
			// same originals every minute.
			stalled := refused > 0 && refused == len(candidates) && next.Page == cursor.Page
			if _, e = tx.Exec(ctx, `UPDATE documents.integration_sources SET cursor=$2,status_code='input_failed',failures=least(failures+1,1000),
 next_poll_at=clock_timestamp()+CASE WHEN $3 THEN make_interval(secs=>least(3600,60*(failures+1))) ELSE interval '60 seconds' END WHERE id=$1`, source, cursorBytes, stalled); e != nil {
				return e
			}
			tag, finishErr = tx.Exec(ctx, `UPDATE core.jobs SET state='failed',last_error='document input failed',finished_at=clock_timestamp(),lease_token=NULL,lease_until=NULL WHERE id=$1 AND lease_token=$2 AND lease_until>clock_timestamp()`, job, lease)
		}
		if finishErr != nil {
			return finishErr
		}
		if tag.RowsAffected() != 1 {
			return nil
		}
		e = audit.CommitDetached(ctx, tx)
		keep = e == nil || !audit.CommitFailed(e)
		if e == nil && partial != nil {
			// The source shows the failure; the log tells its reason.
			w.Log.Warn("document input poll partly failed", "source_id", source, "error", partial.Err)
		}
		return e
	}
	if e != nil {
		return e
	}
	_, e = tx.Exec(ctx, `UPDATE core.jobs SET state='failed',last_error='document input failed',finished_at=clock_timestamp(),lease_token=NULL,lease_until=NULL WHERE id=$1 AND lease_token=$2 AND lease_until>clock_timestamp()`, job, lease)
	if e != nil {
		return e
	}
	if e = tx.Commit(ctx); e == nil {
		w.Log.Warn("document input poll failed", "source_id", source, "error", err)
	}
	return e
}

func documentInputMedia(raw []byte) (string, error) {
	if len(raw) == 0 || len(raw) > 10<<20 {
		return "", errors.New("document input file limit reached")
	}
	if bytes.HasPrefix(raw, []byte("%PDF-")) {
		return "application/pdf", nil
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || int64(cfg.Width)*int64(cfg.Height) > 20000000 || format != "jpeg" && format != "png" {
		return "", errors.New("document input must be a bounded PDF, JPEG or PNG")
	}
	if _, _, err = image.Decode(bytes.NewReader(raw)); err != nil {
		return "", errors.New("document input image is corrupt")
	}
	return "image/" + format, nil
}

// importedDocumentKeys reports which of keys the source has imported, so its
// Paperless sweep does not download them again. Paperless keys name their
// instance and the document's revision, so receipts of another instance or
// of another revision, and receipts by document id alone, do not count.
func (w *Worker) importedDocumentKeys(ctx context.Context, source string, keys []string) (map[string]bool, error) {
	rows, err := w.Pool.Query(ctx, `SELECT DISTINCT remote_key FROM documents.import_receipts WHERE source_id=$1 AND remote_key=ANY($2)`, source, keys)
	if err != nil {
		return nil, err
	}
	imported, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	known := make(map[string]bool, len(imported))
	for _, key := range imported {
		known[key] = true
	}
	return known, nil
}
