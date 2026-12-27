package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"household/internal/audit"
	"household/internal/auth"
	"household/internal/store"
	"household/internal/value"

	"github.com/jackc/pgx/v5"
)

// originalName bounds an uploaded filename to 200 characters, keeping a short
// extension. Rune conversion also replaces invalid UTF-8, which PostgreSQL rejects.
func originalName(name string) string {
	runes := []rune(name)
	if len(runes) <= 200 {
		return string(runes)
	}
	extension := []rune(filepath.Ext(name))
	if len(extension) > 10 {
		extension = nil
	}
	return string(runes[:200-len(extension)]) + string(extension)
}

func sanitizeUpload(data []byte) ([]byte, string, error) {
	kind := http.DetectContentType(data)
	if kind == "application/pdf" {
		if !bytes.HasPrefix(data, []byte("%PDF-")) {
			return nil, "", errors.New("ungültiges PDF")
		}
		return data, kind, nil
	}
	if kind != "image/jpeg" && kind != "image/png" {
		return nil, "", errors.New("nur JPEG, PNG und PDF zulässig")
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || int64(cfg.Width)*int64(cfg.Height) > 20000000 {
		return nil, "", errors.New("bild ungültig oder größer als 20 Megapixel")
	}
	decoded, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", errors.New("bild kann nicht gelesen werden")
	}
	var clean bytes.Buffer
	if kind == "image/jpeg" {
		err = jpeg.Encode(&clean, decoded, &jpeg.Options{Quality: 90})
	} else {
		err = png.Encode(&clean, decoded)
	}
	if err != nil {
		return nil, "", err
	}
	if clean.Len() > 10<<20 {
		return nil, "", errors.New("aufbereitetes Bild ist größer als 10 MiB")
	}
	return clean.Bytes(), kind, nil
}

// A parsed multipart body stays in memory, up to the 12 MiB request limit, or
// in temporary files until its handler returns, so bodies are parsed under
// slots. require parses a native form, whose CSRF token is inside the body,
// under a form slot before the handler checks whether the user may write. A
// handler parses a multipart body whose token came in a header on its first
// form access, so require holds a form slot for such a body until the handler
// returns, unless the handler takes a parse slot of its own after its write
// check (ownParseSlot). The form slots of members who may write are
// formParses, those of every other member readerParses. A native upload of a
// member who may write parses under nativeUploadParses, so neither other
// forms nor, before its CSRF check, the upload slots make it wait. The CSV
// import serves only members who may write: require refuses the import of any
// other member unread and reads every other import body, whether its token
// comes inside it or in a header, under one of importParses, so neither
// stalled forms elsewhere nor the imports of readers hold the capacity of CSV
// previews. An upload handler takes one of uploadParses only after its write
// check, also for a native form, so form traffic of users who cannot upload
// never holds the capacity of authorized uploads. The recipe import page sends
// its token in a header, so the recipe import handler parses such a body
// itself, under one of recipeParses after its write check; a native form that
// require already parsed under a form slot takes no second slot.
var (
	formParses         = make(chan struct{}, 4)
	readerParses       = make(chan struct{}, 4)
	nativeUploadParses = make(chan struct{}, 4)
	importParses       = make(chan struct{}, 4)
	uploadParses       = make(chan struct{}, 4)
	recipeParses       = make(chan struct{}, 4)
)

// waitParseSlot takes a slot of pool. It reports false, without a slot, when
// the request ended first.
func waitParseSlot(ctx context.Context, pool chan struct{}) bool {
	select {
	case pool <- struct{}{}:
		return true
	default:
	}
	if parseSlotHook != nil {
		parseSlotHook(pool)
	}
	select {
	case pool <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

// parseSlotHook lets tests observe a request about to wait for a slot of a
// full pool; it is nil in production.
var parseSlotHook func(pool chan struct{})

// multipartForm reports whether ParseMultipartForm reads r's body as a
// multipart form.
func multipartForm(r *http.Request) bool {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && media == "multipart/form-data"
}

// archiveUpload reports whether r is the backup archive upload, which streams
// its body under its own limit.
func archiveUpload(r *http.Request) bool {
	return r.Method == http.MethodPost && r.URL.Path == "/api/v1/core/backup/upload"
}

// csvImportPattern routes the CSV import of a module entity, which its
// native form sends.
const csvImportPattern = "POST /api/v1/m/{module}/{entity}/import"

// csvImport reports whether r is the CSV import, which only members who may
// write can use.
func csvImport(r *http.Request) bool {
	return r.Pattern == csvImportPattern
}

// fileUpload reports whether r is an upload of a file to a record, a
// document or a meter reading, whose handler takes an upload slot.
func fileUpload(r *http.Request) bool {
	switch r.Pattern {
	case "POST /api/v1/m/{module}/{entity}/{id}/attachments",
		"POST /api/v1/documents/{id}/original",
		"POST /api/v1/meters/readings/{id}/photo":
		return true
	}
	return false
}

// ownParseSlot reports whether the handler of r parses a multipart body whose
// token came in a header under a parse slot of its own, taken after its write
// check: the uploads and the recipe import. The archive upload streams its
// body and never parses it as a form.
func ownParseSlot(r *http.Request) bool {
	return fileUpload(r) || r.Pattern == "POST /api/v1/recipe-imports/previews" || archiveUpload(r)
}

func (s *Server) upload(w http.ResponseWriter, r *http.Request) {
	s.Store.Gate.RLock()
	defer s.Store.Gate.RUnlock()
	m, e, err := s.resolve(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !identity(r).CanWrite() {
		s.fail(w, r, store.ErrForbidden)
		return
	}
	rid := r.PathValue("id")
	if !value.ValidUUID(rid) {
		s.fail(w, r, store.ErrNotFound)
		return
	}
	// The first form access parses the whole body, unless require already
	// parsed a native form, under a native upload slot for a member who may
	// write. Either way the authorized upload holds an upload slot of its own
	// until it returns, and the slot is free again only after the body's
	// temporary files are removed; this deferred call runs after the uploaded
	// file is closed.
	if !waitParseSlot(r.Context(), uploadParses) {
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
		<-uploadParses
	}()
	generation, _ := strconv.ParseInt(r.FormValue("generation"), 10, 64)
	energyPhoto := r.Pattern == "POST /api/v1/meters/readings/{id}/photo"
	var photoRevision int64
	var photoDigest [32]byte
	var photoReceipt store.Record
	if energyPhoto {
		photoRevision, err = strconv.ParseInt(r.FormValue("reading_revision"), 10, 64)
		if err != nil || photoRevision < 1 || !value.ValidUUID(r.Header.Get("Idempotency-Key")) || r.FormValue("capture") != "false" {
			s.fail(w, r, store.Invalid{Message: "Ablesung, Version und unveränderten Fotovorgang erneut prüfen"})
			return
		}
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		s.fail(w, r, store.Invalid{Message: "Datei fehlt"})
		return
	}
	defer func() { _ = file.Close() }()
	if header.Size > 10<<20 {
		s.fail(w, r, store.Invalid{Message: "Datei maximal 10 MiB"})
		return
	}
	select {
	case s.imageSlots <- struct{}{}:
		defer func() { <-s.imageSlots }()
	case <-r.Context().Done():
		return
	}
	raw, err := io.ReadAll(io.LimitReader(file, (10<<20)+1))
	if err != nil || len(raw) == 0 || len(raw) > 10<<20 {
		s.fail(w, r, store.Invalid{Message: "Datei leer oder zu groß"})
		return
	}
	clean, kind, err := sanitizeUpload(raw)
	if m.ID == "documents" && err == nil {
		// Documents retain exact original bytes; previews are separate sanitized derivatives.
		clean = raw
	}
	if energyPhoto && err == nil && kind != "image/jpeg" && kind != "image/png" {
		err = errors.New("ablesefoto muss JPEG oder PNG sein")
	}
	if err != nil {
		s.fail(w, r, store.Invalid{Message: err.Error()})
		return
	}
	if energyPhoto {
		rawDigest := sha256.Sum256(raw)
		proof, proofErr := json.Marshal([]any{rid, generation, photoRevision, header.Filename, rawDigest[:]})
		if proofErr != nil {
			s.fail(w, r, proofErr)
			return
		}
		photoDigest = sha256.Sum256(proof)
	}
	tx, err := s.Store.BeginMutation(r.Context(), identity(r), m.ID, generation)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()
	if m.ID == "documents" {
		if _, err = tx.Exec(r.Context(), "SELECT pg_advisory_xact_lock(hashtextextended('household/documents/'||$1::text,0))", identity(r).HouseholdID); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if _, err = tx.Exec(r.Context(), "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", "upload-quota/"+identity(r).HouseholdID); err != nil {
		s.fail(w, r, err)
		return
	}
	if err = s.Store.LockResource(r.Context(), tx, identity(r), m.ID, e.ID, rid); err != nil {
		s.fail(w, r, err)
		return
	}
	if energyPhoto {
		var replayed bool
		photoReceipt, replayed, err = s.Store.PrepareEnergyPhoto(r.Context(), tx, identity(r), r.Header.Get("Idempotency-Key"),
			rid, generation, photoRevision, photoDigest[:])
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if replayed {
			writeJSON(w, http.StatusOK, photoReceipt)
			return
		}
	}
	var documentReceipt store.Record
	var documentDigest [32]byte
	if m.ID == "documents" {
		version, parseErr := strconv.ParseInt(r.FormValue("document_version"), 10, 64)
		if parseErr != nil || version < 1 || r.FormValue("capture") == "true" {
			s.fail(w, r, store.Invalid{Message: "Dokumentversion bestätigen; Texterkennung im Dokumentarbeitsbereich starten"})
			return
		}
		rawHash := sha256.Sum256(raw)
		proof, proofErr := json.Marshal([]any{rid, generation, version, header.Filename, r.FormValue("current"), rawHash[:]})
		if proofErr != nil {
			s.fail(w, r, proofErr)
			return
		}
		documentDigest = sha256.Sum256(proof)
		var replayed bool
		documentReceipt, replayed, err = store.PrepareDocumentUpload(r.Context(), tx, identity(r), rid, r.Header.Get("Idempotency-Key"), version, generation, documentDigest[:])
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if replayed {
			writeJSON(w, http.StatusOK, documentReceipt)
			return
		}
	}
	var used int64
	if err = tx.QueryRow(r.Context(), store.UploadQuotaUsedQuery, identity(r).HouseholdID).Scan(&used); err != nil {
		s.fail(w, r, err)
		return
	}
	if used+int64(len(clean)) > s.Cfg.UploadQuota {
		s.fail(w, r, store.Invalid{Message: "Speicherlimit des Haushalts erreicht"})
		return
	}
	// Image uploads and OCR captures queue work in the single shared worker queue.
	// Bound what one member may have outstanding so uploads cannot hold back other
	// members' and the system's background jobs. A PDF without capture queues no
	// job, so only the storage quota above applies to it.
	if added := uploadJobsAdded(kind, r.FormValue("capture") == "true", s.Cfg.OCREnabled); added > 0 {
		var outstanding int
		if err = tx.QueryRow(r.Context(), uploadJobsOutstandingQuery, identity(r).HouseholdID, identity(r).UserID).Scan(&outstanding); err != nil {
			s.fail(w, r, err)
			return
		}
		if outstanding+added > maxOutstandingUploadJobs {
			w.Header().Set("Retry-After", "30")
			s.fail(w, r, auth.ErrLimited)
			return
		}
	}
	if err = os.MkdirAll(s.Cfg.UploadDir, 0750); err != nil {
		s.fail(w, r, err)
		return
	}
	root, err := os.OpenRoot(s.Cfg.UploadDir)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer func() { _ = root.Close() }()
	aid := value.UUID()
	key := value.UUID()
	out, err := root.OpenFile(key, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// The file stays once the attachment row may be committed.
	keep := false
	defer func() {
		if !keep {
			_ = root.Remove(key)
		}
	}()
	_, err = out.Write(clean)
	if err == nil {
		err = out.Sync()
	}
	closeErr := out.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	name := originalName(filepath.Base(strings.ReplaceAll(header.Filename, "\\", "/")))
	sum := sha256.Sum256(clean)
	var financeSources []store.FinanceResourceRef
	if m.ID == "expenses" && (e.ID == "entries" || e.ID == "entry_lines") {
		financeSources = []store.FinanceResourceRef{{Kind: e.ID, ID: rid}}
	}
	financeOperation, err := s.Store.PrepareFinanceArtifact(r.Context(), tx, identity(r), "attachment", aid, financeSources)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	_, err = tx.Exec(r.Context(), "INSERT INTO core.attachments(id,household_id,module_id,module_generation,resource_type,resource_id,storage_key,original_name,media_type,size_bytes,sha256,uploaded_by) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)", aid, identity(r).HouseholdID, m.ID, generation, e.ID, rid, key, name, kind, len(clean), sum[:], identity(r).UserID)
	if err == nil && kind != "application/pdf" {
		payload, _ := json.Marshal(store.Record{"attachment_id": aid, "storage_key": key})
		_, err = tx.Exec(r.Context(), "INSERT INTO core.jobs(household_id,module_id,module_generation,kind,payload,dedupe_key) VALUES($1,$2,$3,'thumbnail',$4,$5)", identity(r).HouseholdID, m.ID, generation, payload, "thumbnail/"+aid)
	}
	captureID := ""
	if err == nil && r.FormValue("capture") == "true" {
		captureID = value.UUID()
		captureOperation, prepareErr := s.Store.PrepareFinanceArtifact(r.Context(), tx, identity(r), "capture", captureID,
			[]store.FinanceResourceRef{{Kind: "attachment", ID: aid}})
		err = prepareErr
		if err == nil {
			_, err = tx.Exec(r.Context(), "INSERT INTO core.capture_jobs(id,household_id,module_id,module_generation,source_attachment_id,target_schema,extracted_values) VALUES($1,$2,$3,$4,$5,$6,'{}')", captureID, identity(r).HouseholdID, m.ID, generation, aid, e.ID)
		}
		if err == nil && s.Cfg.OCREnabled && kind != "application/pdf" {
			_, err = tx.Exec(r.Context(), "UPDATE core.capture_jobs SET state='extracting',provider='tesseract' WHERE id=$1", captureID)
			if err == nil {
				payload, _ := json.Marshal(store.Record{"capture_id": captureID, "storage_key": key})
				_, err = tx.Exec(r.Context(), "INSERT INTO core.jobs(household_id,module_id,module_generation,kind,payload,dedupe_key) VALUES($1,$2,$3,'capture_ocr',$4,$5)", identity(r).HouseholdID, m.ID, generation, payload, "capture/"+captureID)
			}
		}
		if err == nil {
			err = s.Store.CompleteFinanceArtifact(r.Context(), tx, identity(r), captureOperation)
		}
	}
	if err == nil {
		err = store.Audit(r.Context(), tx, identity(r), m.ID, e.ID, rid, "attachment_upload", trace(r))
	}
	if err == nil {
		err = s.Store.CompleteFinanceArtifact(r.Context(), tx, identity(r), financeOperation)
	}
	if err == nil && energyPhoto {
		photoReceipt, err = store.SaveEnergyPhotoReceipt(r.Context(), tx, identity(r), r.Header.Get("Idempotency-Key"),
			rid, aid, generation, photoRevision, photoDigest[:])
	}
	if err == nil && m.ID == "documents" {
		documentReceipt, err = store.RegisterDocumentOriginal(r.Context(), tx, identity(r), rid, aid, "upload", generation, r.FormValue("current") == "true")
		if err == nil {
			err = store.SaveDocumentUploadReceipt(r.Context(), tx, identity(r), r.Header.Get("Idempotency-Key"), generation, documentDigest[:], documentReceipt)
		}
	}
	if err == nil {
		// A closed request must not cut the commit short; after a commit with
		// an unknown outcome the file stays for the orphan scan to judge.
		err = audit.CommitDetached(r.Context(), tx)
		keep = err == nil || !audit.CommitFailed(err)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if m.ID == "documents" {
		writeJSON(w, http.StatusCreated, documentReceipt)
		return
	}
	if energyPhoto {
		writeJSON(w, http.StatusCreated, photoReceipt)
		return
	}
	if captureID != "" {
		http.Redirect(w, r, "/capture/"+captureID, http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/m/"+m.ID+"/"+e.ID+"/"+rid, http.StatusSeeOther)
}
func (s *Server) attachmentList(w http.ResponseWriter, r *http.Request) {
	s.Store.Gate.RLock()
	defer s.Store.Gate.RUnlock()
	m, e, err := s.resolve(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if _, err = s.Store.Get(r.Context(), identity(r), m, e, r.PathValue("id")); err != nil {
		s.fail(w, r, err)
		return
	}
	actor := identity(r)
	rows, err := s.Pool.Query(r.Context(), `SELECT id,original_name,media_type,size_bytes,EXISTS(SELECT 1 FROM core.attachment_derivatives d
 WHERE d.attachment_id=a.id AND variant='preview' AND core.finance_artifact_visible($1,$5,$6,$7,$8,'attachment_derivative',d.id,'view'))
 FROM core.attachments a WHERE household_id=$1 AND module_id=$2 AND resource_type=$3 AND resource_id=$4 AND state='ready'
 AND core.finance_artifact_visible($1,$5,$6,$7,$8,'attachment',a.id,'view') ORDER BY created_at DESC LIMIT 100`, actor.HouseholdID,
		m.ID, e.ID, r.PathValue("id"), actor.UserID, actor.MembershipID, actor.SessionID, actor.AuthVersion)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer rows.Close()
	items := []store.Record{}
	for rows.Next() {
		var id, name, kind string
		var size int64
		var preview bool
		if err = rows.Scan(&id, &name, &kind, &size, &preview); err != nil {
			s.fail(w, r, err)
			return
		}
		items = append(items, store.Record{"id": id, "name": name, "media_type": kind, "size": size, "preview": preview})
	}
	if err = rows.Err(); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, items)
}
func (s *Server) download(w http.ResponseWriter, r *http.Request) {
	// File responses never cross a module disable; a pending change waits (bounded) instead.
	s.Store.Gate.RLock()
	defer s.Store.Gate.RUnlock()
	file, name, kind, err := s.openDownload(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	if strings.HasSuffix(r.URL.Path, "/preview") {
		w.Header().Set("Content-Disposition", "inline")
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	http.ServeContent(w, r, name, info.ModTime(), file)
}

// maxOutstandingUploadJobs bounds pending or running thumbnail and capture jobs
// created by one member's uploads. Jobs of a disabled module or an old module
// generation are not counted: the worker cannot claim them, so they would
// otherwise block uploads to enabled modules indefinitely. A running job counts
// even on its final attempt (the claim already incremented attempts). Jobs of
// automatic document intake (origin document_input) belong to no member's
// manual budget; their bytes still count against the household storage quota.
const maxOutstandingUploadJobs = 20

// uploadJobsAdded counts the jobs an upload queues, exactly as the handler
// queues them: a thumbnail for every image, and an OCR job for an image
// capture while OCR is enabled. A PDF queues none.
func uploadJobsAdded(kind string, capture, ocr bool) int {
	if kind == "application/pdf" {
		return 0
	}
	if capture && ocr {
		return 2
	}
	return 1
}

const uploadJobsOutstandingQuery = `SELECT count(*) FROM core.jobs j JOIN core.attachments a ON a.household_id=j.household_id
 AND a.id::text=coalesce(j.payload->>'attachment_id',(SELECT c.source_attachment_id::text FROM core.capture_jobs c WHERE c.id::text=j.payload->>'capture_id'))
 WHERE j.household_id=$1 AND j.kind IN('thumbnail','capture_ocr') AND a.uploaded_by=$2 AND j.payload->>'origin' IS NULL
 AND (j.state='running' OR j.state='pending' AND j.attempts<j.max_attempts)
 AND EXISTS(SELECT 1 FROM core.module_states m WHERE m.household_id=j.household_id AND m.module_id=j.module_id
  AND m.state='enabled' AND m.data_generation=j.module_generation)`

// downloadAttachmentQuery returns the visible, ready attachment of an enabled
// module generation together with its owning record.
const downloadAttachmentQuery = `SELECT a.module_id,a.resource_type,a.resource_id,a.storage_key,a.original_name,a.media_type FROM core.attachments a
 JOIN core.module_states m ON m.household_id=a.household_id AND m.module_id=a.module_id AND m.state='enabled' AND m.data_generation=a.module_generation
 WHERE a.id=$1 AND a.household_id=$2 AND a.state='ready' AND core.finance_artifact_visible($2,$3,$4,$5,$6,'attachment',a.id,'view')`

// openDownload authorizes in a short read transaction that ends before a possibly
// slow client is served, so downloads do not pin pool connections or idle in a
// transaction; the open descriptor keeps the authorized bytes readable.
//
// It never holds one pool connection while waiting for another: the owning
// record is authorized through Store.Get before the transaction opens, and the
// transaction then re-reads the attachment so the authorized record still owns it.
// Holding the transaction across Store.Get let concurrent downloads take every
// pool connection while each waited for a second one.
func (s *Server) openDownload(r *http.Request) (file *os.File, name, kind string, err error) {
	if !value.ValidUUID(r.PathValue("id")) {
		return nil, "", "", store.ErrNotFound
	}
	actor := identity(r)
	args := []any{r.PathValue("id"), actor.HouseholdID, actor.UserID, actor.MembershipID, actor.SessionID, actor.AuthVersion}
	var mid, entity, rid, key string
	err = s.Pool.QueryRow(r.Context(), downloadAttachmentQuery, args...).Scan(&mid, &entity, &rid, &key, &name, &kind)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", "", store.ErrNotFound
	}
	if err != nil {
		return nil, "", "", err
	}
	// Only the Core lookup above names the owning module: a Fuel file follows
	// the Fuel routes and is not served while the database contract is not
	// known to hold.
	if mid == "fuel" && !s.contractsPassed() {
		return nil, "", "", errFuelContract
	}
	m, ok := s.Store.Module(mid)
	if !ok {
		return nil, "", "", store.ErrNotFound
	}
	e, ok := m.Entity(entity)
	if !ok {
		return nil, "", "", store.ErrNotFound
	}
	if _, err = s.Store.Get(r.Context(), actor, m, e, rid); err != nil {
		return nil, "", "", err
	}
	tx, err := s.Pool.Begin(r.Context())
	if err != nil {
		return nil, "", "", err
	}
	defer func() { _ = tx.Rollback(r.Context()) }()
	var lockedModule, lockedEntity, lockedRecord string
	err = tx.QueryRow(r.Context(), downloadAttachmentQuery+" FOR SHARE OF a", args...).Scan(&lockedModule, &lockedEntity, &lockedRecord, &key, &name, &kind)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", "", store.ErrNotFound
	}
	if err != nil {
		return nil, "", "", err
	}
	if lockedModule != mid || lockedEntity != entity || lockedRecord != rid {
		return nil, "", "", store.ErrNotFound
	}
	if err = s.Store.LockFinanceArtifact(r.Context(), tx, actor, "attachment", r.PathValue("id"), "view"); err != nil {
		return nil, "", "", err
	}
	if !value.ValidUUID(key) {
		return nil, "", "", store.ErrNotFound
	}
	if strings.HasSuffix(r.URL.Path, "/preview") {
		var derivativeID string
		if err = tx.QueryRow(r.Context(), "SELECT id,storage_key,media_type FROM core.attachment_derivatives WHERE attachment_id=$1 AND variant='preview'", r.PathValue("id")).Scan(&derivativeID, &key, &kind); err != nil {
			return nil, "", "", store.ErrNotFound
		}
		if err = s.Store.LockFinanceArtifact(r.Context(), tx, actor, "attachment_derivative", derivativeID, "view"); err != nil {
			return nil, "", "", err
		}
		if !value.ValidUUID(key) {
			return nil, "", "", store.ErrNotFound
		}
	}
	root, err := os.OpenRoot(s.Cfg.UploadDir)
	if err != nil {
		return nil, "", "", err
	}
	defer func() { _ = root.Close() }()
	if file, err = root.Open(key); err != nil {
		return nil, "", "", store.ErrNotFound
	}
	return file, name, kind, nil
}
func (s *Server) capturePage(w http.ResponseWriter, r *http.Request) {
	s.Store.Gate.RLock()
	defer s.Store.Gate.RUnlock()
	if !value.ValidUUID(r.PathValue("id")) {
		s.fail(w, r, store.ErrNotFound)
		return
	}
	var mid, entity, aid, state, source, sourceType, sourceID string
	var generation int64
	var raw []byte
	err := s.Pool.QueryRow(r.Context(), `SELECT c.module_id,c.target_schema,c.source_attachment_id,c.state,c.module_generation,
		coalesce(c.extracted_values,'{}'),c.source_text,a.resource_type,a.resource_id
		FROM core.capture_jobs c JOIN core.attachments a ON a.id=c.source_attachment_id
		AND a.household_id=c.household_id AND a.module_id=c.module_id AND a.module_generation=c.module_generation AND a.state='ready'
		JOIN core.module_states m ON m.household_id=c.household_id AND m.module_id=c.module_id
		AND m.state='enabled' AND m.data_generation=c.module_generation
		WHERE c.id=$1 AND c.household_id=$2 AND c.expires_at>now()
		AND core.finance_artifact_visible($2,$3,$4,$5,$6,'capture',c.id,'view')`, r.PathValue("id"), identity(r).HouseholdID,
		identity(r).UserID, identity(r).MembershipID, identity(r).SessionID, identity(r).AuthVersion).Scan(&mid, &entity, &aid, &state, &generation, &raw, &source, &sourceType, &sourceID)
	if errors.Is(err, pgx.ErrNoRows) {
		s.fail(w, r, store.ErrNotFound)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// A Fuel capture shows a vehicle and its recognized text: like a Fuel
	// download, it waits for the database contract.
	if mid == "fuel" && !s.contractsPassed() {
		s.fail(w, r, errFuelContract)
		return
	}
	m, known := s.Store.Module(mid)
	st, enabled := s.Store.State(mid)
	e, exists := m.Entity(entity)
	if !known || !enabled || !exists || st.Generation != generation {
		s.fail(w, r, store.ErrNotFound)
		return
	}
	sourceEntity, sourceExists := m.Entity(sourceType)
	if !sourceExists {
		s.fail(w, r, store.ErrNotFound)
		return
	}
	// OCR content follows the same live source boundary as private downloads.
	sourceRecord, sourceErr := s.Store.Get(r.Context(), identity(r), m, sourceEntity, sourceID)
	if sourceErr != nil {
		s.fail(w, r, sourceErr)
		return
	}
	if mid == "documents" && sourceRecord["archived_at"] != nil {
		s.fail(w, r, store.ErrNotFound)
		return
	}
	if state == "extracting" {
		p := s.page(r, "Lokale Texterkennung läuft")
		p.View = "message"
		p.Success = "Das Bild wird lokal verarbeitet. Öffne diese Erfassung in wenigen Sekunden erneut."
		p.Extra = map[string]any{"refresh": "/capture/" + r.PathValue("id")}
		s.render(w, r, p)
		return
	}
	if state != "review" {
		s.fail(w, r, store.ErrConflict)
		return
	}
	p := s.page(r, "Erfassung prüfen")
	p.Module = m
	p.Entity = e
	p.Record = store.Record{}
	if p.Record, err = store.DecodeRecord(raw); err != nil {
		s.fail(w, r, err)
		return
	}
	p.References, err = s.references(r, e, p.Record)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if p.Timezone, err = s.entityTimezone(r, e); err != nil {
		s.fail(w, r, err)
		return
	}
	p.View = "capture"
	extra := map[string]any{"id": r.PathValue("id"), "attachment_id": aid, "source_text": source}
	if mid == "documents" {
		extra["document_review_path"] = "/m/documents/workspace/review?id=" + sourceID
	}
	p.Extra = extra
	s.render(w, r, p)
}
func (s *Server) confirmCapture(w http.ResponseWriter, r *http.Request) {
	s.Store.Gate.RLock()
	defer s.Store.Gate.RUnlock()
	in, _, err := s.mutation(w, r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	rid, mid, entity, err := s.Store.ConfirmCapture(r.Context(), identity(r), r.PathValue("id"), trace(r), in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, 200, store.Record{"id": rid, "url": "/m/" + mid + "/" + entity + "/" + rid})
}
