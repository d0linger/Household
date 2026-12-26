package web

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"

	"household/internal/auth"
	"household/internal/csvsafe"
	"household/internal/module"
	"household/internal/store"
	"household/internal/value"
)

// exportSlots bounds the exports any member can start (generic CSV, document
// archives, Finance and vehicle CSV). Each one is buffered in memory up to its
// own budget and holds its slot from before it takes the store gate until the
// file is sent.
var exportSlots = make(chan struct{}, 2)

// adminExportSlots is the administrators' own capacity for the household and
// audit exports, so members' downloads cannot hold every slot needed to
// retrieve household data or audit evidence, and a household archive sent
// slowly to an administrator does not hold a slot members need.
var adminExportSlots = make(chan struct{}, 1)

// takeAdminExportSlot admits a household or audit export into the
// administrators' slot or, while another administrator export holds that one,
// into a free shared slot, which the single shared pool used to admit it to.
// It returns the release function, or nil when every slot is taken.
func takeAdminExportSlot() func() {
	select {
	case adminExportSlots <- struct{}{}:
		return func() { <-adminExportSlots }
	default:
	}
	select {
	case exportSlots <- struct{}{}:
		return func() { <-exportSlots }
	default:
		return nil
	}
}

// exportBudget is the largest generic CSV export served in one response.
const exportBudget = 16 << 20

func (s *Server) exportCSV(w http.ResponseWriter, r *http.Request) {
	select {
	case exportSlots <- struct{}{}:
		defer func() { <-exportSlots }()
	default:
		w.Header().Set("Retry-After", "5")
		s.fail(w, r, store.ErrBusy)
		return
	}
	s.Store.Gate.RLock()
	// The gate guards the reads; sending the finished file does not need it.
	unlockGate := sync.OnceFunc(s.Store.Gate.RUnlock)
	defer unlockGate()
	m, e, err := s.resolve(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	data, err := s.entityCSV(r.Context(), identity(r), m, e, false)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	unlockGate()
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-%s.csv"`, m.ID, e.ID))
	s.writeDownloadBuffer(w, r, data)
}

// entityCSV renders one module entity as the CSV the export endpoint serves,
// with the same 10,000-row and size bounds. The caller holds the store gate.
// entityCSV renders one entity as CSV. complete includes records the list views
// hide (archived and template shopping lists and their items), for the household export.
func (s *Server) entityCSV(ctx context.Context, id auth.Identity, m module.Descriptor, e module.Entity, complete bool) (*downloadBuffer, error) {
	var err error
	// Every module shares the budget; only Expenses and Pantry sources were
	// bounded before, so maximal longtext records could exhaust memory.
	buf := newDownloadBuffer(exportBudget)
	writer := csv.NewWriter(buf)
	header := []string{}
	withPantrySources := m.ID == "pantry" && (e.ID == "products" || e.ID == "packs" || e.ID == "barcodes")
	for _, f := range e.Fields {
		header = append(header, f.Name)
	}
	if withPantrySources {
		header = append(header, "source_provenance")
	}
	if err := writer.Write(header); err != nil {
		return nil, err
	}
	emit := func(rows []store.Record) error {
		var sources map[string]string
		if withPantrySources && len(rows) != 0 {
			ids := make([]string, 0, len(rows))
			for _, row := range rows {
				ids = append(ids, store.String(row["id"]))
			}
			var sourceErr error
			sources, sourceErr = s.Store.PantryFoodFactsExportSources(ctx, id, e.ID, ids)
			if sourceErr != nil {
				return sourceErr
			}
		}
		for _, row := range rows {
			line := make([]string, 0, len(e.Fields))
			for _, f := range e.Fields {
				v := formValue(f, row[f.Name])
				if f.Kind == "text" || f.Kind == "longtext" {
					v = csvsafe.Cell(v)
				}
				line = append(line, v)
			}
			if withPantrySources {
				provenance := sources[store.String(row["id"])]
				if provenance == "" {
					provenance = "[]"
				}
				line = append(line, provenance)
			}
			if err := writer.Write(line); err != nil {
				return budgetError(err, "Export überschreitet die unterstützte Ausgabegröße; Betreiber-Sicherung verwenden")
			}
		}
		writer.Flush()
		return budgetError(writer.Error(), "Export überschreitet die unterstützte Ausgabegröße; Betreiber-Sicherung verwenden")
	}
	if m.ID == "expenses" && (e.ID == "entries" || e.ID == "entry_lines") {
		err = s.Store.ExportFinancial(ctx, id, e.ID, emit)
	} else {
		query := ""
		if complete && m.ID == "shopping" && (e.ID == "lists" || e.ID == "items") {
			query = "is:all"
		}
		for offset := 0; offset < 10000; offset += 100 {
			var rows []store.Record
			rows, err = s.Store.List(ctx, id, m, e, query, 100, offset)
			if err != nil {
				break
			}
			if err = emit(rows); err != nil {
				break
			}
			if len(rows) < 100 {
				break
			}
			if offset == 9900 {
				// Exactly 10,000 records fit; refuse only when another one exists.
				var more []store.Record
				if more, err = s.Store.List(ctx, id, m, e, query, 1, 10000); err == nil && len(more) > 0 {
					err = store.Invalid{Message: "Export umfasst mehr als 10.000 Einträge; bitte über die Betreiber-Sicherung exportieren"}
				}
			}
		}
	}
	if err != nil {
		return nil, err
	}
	writer.Flush()
	if err = writer.Error(); err != nil {
		return nil, budgetError(err, "Export überschreitet die unterstützte Ausgabegröße; Betreiber-Sicherung verwenden")
	}
	return buf, nil
}

func (s *Server) importCSV(w http.ResponseWriter, r *http.Request) {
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
	file, _, err := r.FormFile("file")
	if err != nil {
		s.fail(w, r, store.Invalid{Message: "CSV-Datei erforderlich"})
		return
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(io.LimitReader(file, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 {
		s.fail(w, r, store.Invalid{Message: "CSV-Datei maximal 1 MiB"})
		return
	}
	raw = bytes.TrimPrefix(raw, []byte{239, 187, 191})
	reader := csv.NewReader(bytes.NewReader(raw))
	first := strings.SplitN(string(raw), "\n", 2)[0]
	if strings.Count(first, ";") > strings.Count(first, ",") {
		reader.Comma = ';'
	}
	header, err := reader.Read()
	if err != nil || len(header) > 50 {
		s.fail(w, r, store.Invalid{Message: "Ungültige CSV-Kopfzeile"})
		return
	}
	allowed := map[string]bool{}
	pantrySources := m.ID == "pantry" && (e.ID == "products" || e.ID == "packs" || e.ID == "barcodes")
	for _, f := range e.Fields {
		allowed[f.Name] = true
	}
	if pantrySources {
		allowed["source_provenance"] = true
	}
	seen := map[string]bool{}
	for _, h := range header {
		if !allowed[h] || seen[h] {
			s.fail(w, r, store.Invalid{Message: "Unbekannter oder doppelter Feldname in Kopfzeile"})
			return
		}
		seen[h] = true
	}
	type rowData struct {
		raw     []byte
		message string
	}
	items := []rowData{}
	preview := []store.Record{}
	failures := 0
	for n := 1; ; n++ {
		line, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil || n > 500 {
			s.fail(w, r, store.Invalid{Message: "Ungültige CSV-Zeilen oder mehr als 500 Datensätze"})
			return
		}
		data := map[string]json.RawMessage{}
		sourceMessage := ""
		for i, v := range line {
			if pantrySources && header[i] == "source_provenance" {
				// A CSV cannot create trusted provider provenance. Preserve an
				// attributed export as evidence; fresh adoption has its own review.
				if strings.TrimSpace(v) != "" && strings.TrimSpace(v) != "[]" {
					sourceMessage = "Herkunftsmetadaten sind ein schreibgeschützter Quellenauszug. Datei als Nachweis bewahren; Produktdaten über die Quellenprüfung übernehmen."
				}
				continue
			}
			b, _ := json.Marshal(v)
			data[header[i]] = b
		}
		_, validation := e.Normalize(data, false)
		message := ""
		if sourceMessage != "" {
			message = sourceMessage
			failures++
		} else if validation != nil {
			message = validation.Error()
			failures++
		}
		encoded, err := json.Marshal(data)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		items = append(items, rowData{encoded, message})
		if n <= 50 {
			preview = append(preview, store.Record{"row": n + 1, "values": string(encoded), "error": message})
		}
	}
	if len(items) == 0 {
		s.fail(w, r, store.Invalid{Message: "Keine Datensätze gefunden"})
		return
	}
	state, _ := s.Store.State(m.ID)
	tx, err := s.Store.BeginMutation(r.Context(), identity(r), m.ID, state.Generation)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer rollbackRequest(r, tx)
	batch := value.UUID()
	financeSources := []store.FinanceResourceRef{}
	if m.ID == "expenses" && e.ID == "entry_lines" {
		for _, item := range items {
			var fields map[string]json.RawMessage
			var parent string
			// Bind the same parent identity that normalization stores, so a padded
			// or differently cased ID cannot skip source authorization at staging.
			if json.Unmarshal(item.raw, &fields) == nil && json.Unmarshal(fields["entry_id"], &parent) == nil {
				parent = strings.ToLower(strings.TrimSpace(parent))
			}
			if value.ValidUUID(parent) {
				financeSources = append(financeSources, store.FinanceResourceRef{Kind: "entries", ID: parent})
			}
		}
	}
	financeOperation, err := s.Store.PrepareFinanceImport(r.Context(), tx, identity(r), m.ID, batch, financeSources)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	_, err = tx.Exec(r.Context(), "INSERT INTO core.import_batches(id,household_id,module_id,module_generation,entity,row_count,valid_count,error_count,created_by) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)", batch, identity(r).HouseholdID, m.ID, state.Generation, e.ID, len(items), len(items)-failures, failures, identity(r).UserID)
	for n, x := range items {
		if err != nil {
			break
		}
		messages, _ := json.Marshal([]string{})
		if x.message != "" {
			messages, _ = json.Marshal([]string{x.message})
		}
		_, err = tx.Exec(r.Context(), "INSERT INTO core.import_rows(batch_id,row_number,normalized_values,validation_errors) VALUES($1,$2,$3,$4)", batch, n+1, x.raw, messages)
	}
	if err == nil {
		err = s.Store.CompleteFinanceArtifact(r.Context(), tx, identity(r), financeOperation)
	}
	if err == nil {
		err = tx.Commit(r.Context())
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p := s.page(r, "Import prüfen")
	p.View = "import"
	p.Records = preview
	p.Extra = map[string]any{"count": len(items), "valid": len(items) - failures, "errors": failures, "confirm_url": "/api/v1/core/imports/" + m.ID + "/" + e.ID + "/" + batch + "/confirm"}
	s.render(w, r, p)
}
func (s *Server) confirmImport(w http.ResponseWriter, r *http.Request) {
	s.Store.Gate.RLock()
	defer s.Store.Gate.RUnlock()
	m, e, err := s.resolve(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	state, _ := s.Store.State(m.ID)
	if err = s.Store.ConfirmImport(r.Context(), identity(r), m, e, r.PathValue("id"), trace(r), state.Generation); err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, "/m/"+m.ID+"/"+e.ID, http.StatusSeeOther)
}
