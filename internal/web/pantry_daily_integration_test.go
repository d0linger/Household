//go:build integration

package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"household/internal/database"
	"household/internal/store"
	"household/internal/value"
)

func pantryStockInput(t *testing.T, f *integrationFixture, lid string) store.PantryStockInput {
	t.Helper()
	lot, err := f.app.Store.PantryLotState(f.ctx, f.identity, lid)
	if err != nil {
		t.Fatal(err)
	}
	return store.PantryStockInput{Generation: f.app.Store.States()["pantry"].Generation, Action: "consume", Mode: "amount", Quantity: "1",
		LotVersion: store.Int(lot["version"]), ProductVersion: store.Int(lot["product_version"]), LocationVersion: store.Int(lot["location_version"]),
		MovementCount: store.Int(lot["movement_count"]), Balance: store.String(lot["stock"])}
}

func TestPantryDailyHTTPAndRollbackGuards(t *testing.T) {
	f := newIntegrationFixture(t)
	product, lot := pantryFixture(t, f, "HTTP guards")
	lid := store.String(lot["id"])
	auditCreate(t, f, "pantry", "stock_movements", store.Record{"lot_id": lid, "reason": "receive", "quantity_delta": "3"})
	alias, _ := auditCreate(t, f, "pantry", "barcodes", store.Record{"product_id": product["id"], "code": "0012345678905"})
	in := pantryStockInput(t, f, lid)
	url := "/api/v1/pantry/lots/" + lid + "/consume"
	csrf := f.app.Auth.CSRF(f.token, "session")
	for _, tc := range []struct {
		name, method, path, token, csrf, body string
		want                                  int
	}{
		{"anonymous", http.MethodGet, url, "", "", "", 401},
		{"csrf", http.MethodPost, url, f.token, "", "{}", 403},
		{"unknown field", http.MethodPost, url, f.token, csrf, `{"administrator":true}`, 422},
		{"wrong scalar", http.MethodPost, url, f.token, csrf, `{"movement_count":"1"}`, 422},
		{"review", http.MethodGet, url, f.token, "", "", 200},
		{"barcode", http.MethodGet, "/api/v1/pantry/lookup?code=" + store.String(alias["code"]), f.token, "", "", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, raw, err := f.request(tc.method, tc.path, tc.token, tc.csrf, "application/json", strings.NewReader(tc.body), map[string]string{"Idempotency-Key": value.UUID()})
			if err != nil || r.StatusCode != tc.want {
				t.Fatal(r, string(raw), err)
			}
		})
	}
	in.Quantity = "4"
	if _, err := f.app.Store.MutatePantryStock(f.ctx, f.identity, lid, value.UUID(), value.UUID(), in); err == nil {
		t.Fatal("overconsumption accepted")
	}
	var dirty bool
	if err := f.pool.QueryRow(f.ctx, "SELECT EXISTS(SELECT 1 FROM pantry.stock_operations) OR (SELECT quantity FROM pantry.lot_balances WHERE lot_id=$1)<>3", lid).Scan(&dirty); err != nil || dirty {
		t.Fatal("rejected consumption wrote effects", dirty, err)
	}
	in.Quantity = "1"
	encoded, _ := json.Marshal(in)
	shoppingTestMember(t, f, "pantry-http-reader", "reader")
	readerToken, _, err := f.app.Auth.Login(f.ctx, "pantry-http-reader", integrationPassword, "", "127.0.0.1", "stock-reader-http")
	if err != nil {
		t.Fatal(err)
	}
	readerResponse, readerRaw, err := f.request(http.MethodPost, url, readerToken, f.app.Auth.CSRF(readerToken, "session"), "application/json", strings.NewReader(string(encoded)), map[string]string{"Idempotency-Key": value.UUID()})
	if err != nil || readerResponse.StatusCode != 403 {
		t.Fatal("HTTP reader wrote stock", readerResponse, string(readerRaw), err)
	}
	response, raw, err := f.request(http.MethodPost, url, f.token, csrf, "application/json", strings.NewReader(string(encoded)), map[string]string{"Idempotency-Key": value.UUID()})
	if err != nil || response.StatusCode != 200 {
		t.Fatal("actual HTTP consume", response, string(raw), err)
	}
	result, err := store.DecodeRecord(raw)
	if err != nil {
		t.Fatal(err)
	}
	response, raw, err = f.request(http.MethodGet, "/api/v1/pantry/operations/"+store.String(result["id"]), f.token, "", "", nil, nil)
	if err != nil || response.StatusCode != 200 {
		t.Fatal("operation read", response, string(raw), err)
	}
	response, raw, err = f.request(http.MethodPost, url, f.token, csrf, "application/json", strings.NewReader(string(encoded)), map[string]string{"Idempotency-Key": value.UUID()})
	if err != nil || response.StatusCode != 409 || !strings.Contains(string(raw), `"stock":"2.000000"`) {
		t.Fatal("HTTP conflict omitted current stock", response, string(raw), err)
	}
	if _, err = f.pool.Exec(f.ctx, "INSERT INTO pantry.stock_movements(household_id,lot_id,quantity_delta,reason,reverses_movement_id,created_by) VALUES($1,$2,0.5,'reversal',$3,$4)", f.identity.HouseholdID, lid, result["movement_id"], f.identity.UserID); err == nil {
		t.Fatal("direct reversal amount mismatch accepted")
	}
	if err = f.app.Store.SetModule(f.ctx, f.identity, "pantry", false, f.app.Store.States()["pantry"].Version, value.UUID()); err != nil {
		t.Fatal(err)
	}
	response, raw, err = f.request(http.MethodGet, url, f.token, "", "", nil, nil)
	if err != nil || response.StatusCode != 404 {
		t.Fatal("disabled pantry disclosed review", response, string(raw), err)
	}
}

func TestPantryDailyPriorityPaginationAndDateKinds(t *testing.T) {
	f := newIntegrationFixture(t)
	product, first := pantryFixture(t, f, "priority")
	if _, err := f.pool.Exec(f.ctx, "UPDATE pantry.lots SET best_before_on='2026-10-23' WHERE id=$1", first["id"]); err != nil {
		t.Fatal(err)
	}
	for _, fields := range []store.Record{
		{"notes": "Use-by lot", "use_by_on": "2026-10-24"},
		{"notes": "Opening hint lot", "opened_on": "2026-10-25", "after_open_days": "0", "after_open_source": "user"},
	} {
		fields["product_id"], fields["location_id"], fields["received_on"] = product["id"], first["location_id"], "2026-10-01"
		auditCreate(t, f, "pantry", "lots", fields)
	}
	if _, err := f.pool.Exec(f.ctx, `INSERT INTO pantry.lots(household_id,product_id,location_id,received_on,notes,created_by)
 SELECT $1,$2,$3,'2026-10-01','Undated candidate '||g,$4 FROM generate_series(1,51) g`, f.identity.HouseholdID, product["id"], first["location_id"], f.identity.UserID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, "INSERT INTO pantry.stock_movements(household_id,lot_id,quantity_delta,reason,created_by) SELECT household_id,id,1,'receive',$3 FROM pantry.lots WHERE household_id=$1 AND product_id=$2", f.identity.HouseholdID, product["id"], f.identity.UserID); err != nil {
		t.Fatal(err)
	}
	type page struct {
		Records []store.Record `json:"records"`
		Next    string         `json:"next_cursor"`
	}
	load := func(path string) page {
		t.Helper()
		response, raw, err := f.request(http.MethodGet, path, f.token, "", "", nil, nil)
		if err != nil || response.StatusCode != 200 {
			t.Fatal(response, string(raw), err)
		}
		var result page
		if err = json.Unmarshal(raw, &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	base := "/api/v1/pantry/priority?product=" + store.String(product["id"])
	firstPage := load(base)
	if len(firstPage.Records) != 50 || firstPage.Next == "" {
		t.Fatal("priority sentinel", len(firstPage.Records), firstPage.Next)
	}
	for i, kind := range []string{"best_before", "use_by", "opening_hint", "unknown"} {
		if firstPage.Records[i]["priority_kind"] != kind {
			t.Fatal("date kind or ordering lost", i, firstPage.Records[i])
		}
	}
	secondPage := load(base + "&cursor=" + url.QueryEscape(firstPage.Next))
	if len(secondPage.Records) != 4 || secondPage.Next != "" {
		t.Fatal("unknown-date cursor skipped/repeated rows", len(secondPage.Records), secondPage.Next)
	}
	ids := map[string]bool{}
	for _, item := range append(firstPage.Records, secondPage.Records...) {
		id := store.String(item["id"])
		if ids[id] {
			t.Fatal("candidate repeated", id)
		}
		ids[id] = true
	}
	response, raw, err := f.request(http.MethodGet, base+"&q=changed&cursor="+url.QueryEscape(firstPage.Next), f.token, "", "", nil, nil)
	if err != nil || response.StatusCode != 422 {
		t.Fatal("priority cursor not filter-bound", response, string(raw), err)
	}
}

// A row of "Zuerst verbrauchen" books from what the page, the list and the last answer told it, and never reads the lot
// in between. This walks the same way: half, the rest, and the rest taken back.
func TestPantryDailyPriorityDirectConsumption(t *testing.T) {
	f := newIntegrationFixture(t)
	product, lot := pantryFixture(t, f, "direct consumption")
	lid := store.String(lot["id"])
	auditCreate(t, f, "pantry", "stock_movements", store.Record{"lot_id": lid, "reason": "receive", "quantity_delta": "3"})
	shoppingTestMember(t, f, "pantry-direct-reader", "reader")
	readerToken, _, err := f.app.Auth.Login(f.ctx, "pantry-direct-reader", integrationPassword, "", "127.0.0.1", "direct-reader")
	if err != nil {
		t.Fatal(err)
	}
	generation := f.app.Store.States()["pantry"].Generation
	for _, tc := range []struct{ name, token, writable string }{
		{"writer page", f.token, "true"},
		{"reader page", readerToken, "false"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response, raw, err := f.request(http.MethodGet, "/m/pantry/priority", tc.token, "", "", nil, nil)
			if err != nil || response.StatusCode != 200 {
				t.Fatal(response, string(raw), err)
			}
			page := string(raw)
			if want := fmt.Sprintf(`<section id="pantry-priority" data-generation="%d" data-writable="%s">`, generation, tc.writable); !strings.Contains(page, want) {
				t.Fatal("list page lacks its generation or write right", want)
			}
			// Deferred scripts run in document order: the exact amounts must be ready before the rows use them.
			amounts, rows := strings.Index(page, `/pantry-daily.js"`), strings.Index(page, `/pantry-priority.js"`)
			if amounts < 0 || rows < amounts {
				t.Fatal("exact amounts do not load before the rows", amounts, rows)
			}
		})
	}
	response, raw, err := f.request(http.MethodGet, "/api/v1/pantry/priority?product="+store.String(product["id"]), f.token, "", "", nil, nil)
	if err != nil || response.StatusCode != 200 {
		t.Fatal(response, string(raw), err)
	}
	var list struct {
		Records []store.Record `json:"records"`
	}
	if err = json.Unmarshal(raw, &list); err != nil || len(list.Records) != 1 {
		t.Fatal("list record", string(raw), err)
	}
	row := list.Records[0]
	book := func(key string, detail store.Record) store.Record {
		t.Helper()
		body := store.Record{"generation": generation, "lot_version": row["version"], "product_version": row["product_version"], "location_version": row["location_version"], "movement_count": row["movement_count"], "balance": row["stock"]}
		maps.Copy(body, detail)
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		response, raw, err := f.request(http.MethodPost, "/api/v1/pantry/lots/"+lid+"/consume", f.token, f.app.Auth.CSRF(f.token, "session"), "application/json", bytes.NewReader(encoded), map[string]string{"Idempotency-Key": key})
		if err != nil || response.StatusCode != 200 {
			t.Fatal("booking from the row's own facts refused", response, string(raw), err)
		}
		result, err := store.DecodeRecord(raw)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	adopt := func(result store.Record, quantity, stock string) {
		t.Helper()
		if result["quantity"] != quantity || result["stock_after"] != stock {
			t.Fatal("answer names another amount or stock", result)
		}
		row["stock"], row["movement_count"] = result["stock_after"], result["movement_count"]
	}
	choice := func(mode, quantity string) store.Record {
		return store.Record{"action": "consume", "mode": mode, "quantity": quantity, "pack_id": "", "pack_version": 0, "direct": true}
	}
	key := value.UUID()
	half := book(key, choice("half", ""))
	// A resend after a lost answer carries the same key and the same, by then outdated facts.
	if again := book(key, choice("half", "")); again["movement_id"] != half["movement_id"] {
		t.Fatal("resend booked a second time", half, again)
	}
	adopt(half, "1.500000", "1.500000")
	rest := book(value.UUID(), choice("amount", store.String(row["stock"])))
	adopt(rest, "1.500000", "0.000000")
	adopt(book(value.UUID(), store.Record{"action": "undo", "movement_id": rest["movement_id"]}), "1.500000", "1.500000")
	current, err := f.app.Store.PantryLotState(f.ctx, f.identity, lid)
	if err != nil || current["stock"] != "1.500000" || store.Int(current["movement_count"]) != 4 {
		t.Fatal("row and lot disagree", current, err)
	}
}

// The list offers a direct booking only for a lot that is not past a date, but its page may have been open for days. So
// the server decides, by the household's own day. Kiritimati is 25 hours ahead of Pago Pago: the day before its own has
// always passed there and never yet in Pago Pago.
func TestPantryDailyDirectConsumptionFollowsTheHouseholdDay(t *testing.T) {
	f := newIntegrationFixture(t)
	product, place := pantryFixture(t, f, "direct date")
	live := func(zone string) time.Time {
		t.Helper()
		var today time.Time
		if err := f.owner.QueryRow(f.ctx, "UPDATE core.households SET timezone=$2 WHERE id=$1 RETURNING (clock_timestamp() AT TIME ZONE timezone)::date", f.identity.HouseholdID, zone).Scan(&today); err != nil {
			t.Fatal(err)
		}
		return today
	}
	const ahead, behind = "Pacific/Kiritimati", "Pacific/Pago_Pago"
	today := live(ahead)
	date := func(days int) string { return today.AddDate(0, 0, days).Format(time.DateOnly) }
	for _, tc := range []struct {
		name  string
		dates store.Record
	}{
		{"use by", store.Record{"use_by_on": date(-1), "best_before_on": date(30)}},
		{"best before", store.Record{"best_before_on": date(-1), "use_by_on": date(30)}},
		{"after opening", store.Record{"best_before_on": date(30), "use_by_on": date(30), "opened_on": date(-3), "after_open_days": "2", "after_open_source": "user"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fields := store.Record{"product_id": product["id"], "location_id": place["location_id"], "received_on": "2026-01-01", "notes": "direct " + tc.name}
			maps.Copy(fields, tc.dates)
			lot, _ := auditCreate(t, f, "pantry", "lots", fields)
			lid := store.String(lot["id"])
			auditCreate(t, f, "pantry", "stock_movements", store.Record{"lot_id": lid, "reason": "receive", "quantity_delta": "9"})
			book := func(key string, in store.PantryStockInput) (store.Record, error) {
				return f.app.Store.MutatePantryStock(f.ctx, f.identity, lid, key, value.UUID(), in)
			}
			direct := func() store.PantryStockInput {
				t.Helper()
				in := pantryStockInput(t, f, lid)
				in.Direct = true
				return in
			}
			live(ahead)
			encoded, err := json.Marshal(direct())
			if err != nil {
				t.Fatal(err)
			}
			response, raw, err := f.request(http.MethodPost, "/api/v1/pantry/lots/"+lid+"/consume", f.token, f.app.Auth.CSRF(f.token, "session"), "application/json", bytes.NewReader(encoded), map[string]string{"Idempotency-Key": value.UUID()})
			if err != nil || response.StatusCode != 409 {
				t.Fatal("direct booking past a date", response, string(raw), err)
			}
			refusal, err := store.DecodeRecord(raw)
			if err != nil {
				t.Fatal(err)
			}
			current, _ := refusal["current"].(map[string]any)
			if store.String(current["today"]) < date(0) || current["stock"] != "9.000000" || store.Int(current["movement_count"]) != 1 {
				t.Fatal("the refusal names neither the household's day nor the untouched lot", string(raw))
			}
			reviewed, err := book(value.UUID(), pantryStockInput(t, f, lid))
			if err != nil || reviewed["stock_after"] != "8.000000" {
				t.Fatal("the reviewed form is closed as well", reviewed, err)
			}
			live(behind)
			key, in := value.UUID(), direct()
			booked, err := book(key, in)
			if err != nil || booked["stock_after"] != "7.000000" {
				t.Fatal("direct booking on the last day", booked, err)
			}
			// The date passes before the answer arrives: the repeat brings the stored booking, a new one is refused, and
			// taking it back asks for no date.
			live(ahead)
			if again, err := book(key, in); err != nil || again["movement_id"] != booked["movement_id"] {
				t.Fatal("repeat after the date", again, err)
			}
			if _, err = book(value.UUID(), direct()); !errors.Is(err, store.ErrConflict) {
				t.Fatal("new direct booking after the date", err)
			}
			undo := pantryStockInput(t, f, lid)
			undo.Action, undo.MovementID = "undo", store.String(booked["movement_id"])
			if undone, err := book(value.UUID(), undo); err != nil || undone["stock_after"] != "8.000000" {
				t.Fatal("undo after the date", undone, err)
			}
		})
	}
}

// After an answer that got lost, a refused repeat proves nothing. The view then brings the receipt of that very request
// together with the lot as it is now.
func TestPantryDailyViewBringsTheReceiptOfARequest(t *testing.T) {
	f := newIntegrationFixture(t)
	product, lot := pantryFixture(t, f, "open request")
	lid := store.String(lot["id"])
	auditCreate(t, f, "pantry", "stock_movements", store.Record{"lot_id": lid, "reason": "receive", "quantity_delta": "3"})
	other, _ := auditCreate(t, f, "pantry", "lots", store.Record{"product_id": product["id"], "location_id": lot["location_id"], "received_on": "2026-01-02", "notes": "other lot"})
	member := shoppingTestMember(t, f, "pantry-open-request", "editor")
	view := func(session, lid, key string, status int) store.Record {
		t.Helper()
		response, raw, err := f.request(http.MethodGet, "/api/v1/pantry/lots/"+lid+"/consume?request_key="+key, session, "", "", nil, nil)
		if err != nil || response.StatusCode != status {
			t.Fatal(response, string(raw), err)
		}
		record, err := store.DecodeRecord(raw)
		if err != nil {
			t.Fatal(err)
		}
		return record
	}
	// Beside the lot and the receipt an answer about a request names whose it was looked for and the module generation.
	names := func(record store.Record, member, household string) bool {
		return record["member"] == member && record["household"] == household && store.Int(record["generation"]) == f.app.Store.States()["pantry"].Generation
	}
	// What the view says about a request, and the stock it shows beside that.
	told := func(key string) (map[string]any, string) {
		t.Helper()
		record := view(f.token, lid, key, 200)
		receipt, _ := record["receipt"].(map[string]any)
		current, _ := record["lot"].(map[string]any)
		if _, named := record["receipt"]; !named || key != "" && !names(record, f.identity.UserID, f.identity.HouseholdID) {
			t.Fatal("the view is silent about the request or about whose it was looked for", record)
		}
		return receipt, store.String(current["stock"])
	}
	key, undoKey, memberKey := value.UUID(), value.UUID(), value.UUID()
	if receipt, stock := told(key); receipt != nil || stock != "3.000000" {
		t.Fatal("a request that never arrived has a receipt", receipt, stock)
	}
	in := pantryStockInput(t, f, lid)
	in.Mode, in.Quantity, in.Direct = "half", "", true
	booked, err := f.app.Store.MutatePantryStock(f.ctx, f.identity, lid, key, value.UUID(), in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.app.Store.MutatePantryStock(f.ctx, member, lid, memberKey, value.UUID(), pantryStockInput(t, f, lid)); err != nil {
		t.Fatal(err)
	}
	receipt, stock := told(key)
	if receipt["kind"] != "consume" || receipt["movement_id"] != booked["movement_id"] || receipt["quantity"] != "1.500000" || receipt["stock_after"] != "1.500000" || stock != "0.500000" {
		t.Fatal("the receipt or the stock of now is missing", receipt, stock)
	}
	if receipt, _ = told(memberKey); receipt != nil {
		t.Fatal("another member's request disclosed", receipt)
	}
	// Once that member has signed in in the same browser, the page cannot send its request in their name, where no receipt
	// would be found: its token belongs to the session before.
	token, _, err := f.app.Auth.Login(f.ctx, "pantry-open-request", integrationPassword, "", "127.0.0.1", "open-request")
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	response, raw, err := f.request(http.MethodPost, "/api/v1/pantry/lots/"+lid+"/consume", token, f.app.Auth.CSRF(f.token, "session"), "application/json", bytes.NewReader(encoded), map[string]string{"Idempotency-Key": key})
	if err != nil || response.StatusCode != http.StatusForbidden {
		t.Fatal("another member's session accepts this page's token", response, string(raw), err)
	}
	// Asked in that session, the view finds no receipt either. It names the member whose receipts it has searched, so the
	// page does not take that for "not booked".
	if record := view(token, lid, key, 200); record["receipt"] != nil || !names(record, member.UserID, member.HouseholdID) {
		t.Fatal("another member's answer passes for this member's", record)
	}
	// That there is no such lot is an answer about a request as well, because a 404 is also what a pantry that is switched
	// off says. To another household every lot of this one is missing, and the answer names that household.
	foreign := f.identity
	foreign.HouseholdID = value.UUID()
	abroad, err := f.app.Store.PantryConsumptionView(f.ctx, foreign, lid, key)
	if err != nil {
		t.Fatal(err)
	}
	for household, record := range map[string]store.Record{f.identity.HouseholdID: view(f.token, value.UUID(), key, 200), foreign.HouseholdID: abroad} {
		lot, named := record["lot"]
		receipt, answered := record["receipt"]
		if !named || !answered || lot != nil || receipt != nil || !names(record, f.identity.UserID, household) {
			t.Fatal("an answer about a missing lot", record)
		}
	}
	view(f.token, value.UUID(), "", 404)
	if receipt, _ = told(""); receipt != nil {
		t.Fatal("receipt without a request", receipt)
	}
	if record := view(f.token, store.String(other["id"]), key, 200); record["receipt"] != nil {
		t.Fatal("receipt on another lot", record["receipt"])
	}
	view(f.token, lid, "1", 422)
	// The case that leaves a booking open: the pantry is switched off before the repeat, and on again later.
	module := func(enabled bool) {
		t.Helper()
		if err := f.app.Store.SetModule(f.ctx, f.identity, "pantry", enabled, f.app.Store.States()["pantry"].Version, value.UUID()); err != nil {
			t.Fatal(err)
		}
	}
	module(false)
	if _, err = f.app.Store.MutatePantryStock(f.ctx, f.identity, lid, key, value.UUID(), in); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("repeat while the pantry is off", err)
	}
	view(f.token, lid, key, 404)
	module(true)
	if receipt, stock = told(key); receipt["movement_id"] != booked["movement_id"] || stock != "0.500000" {
		t.Fatal("receipt lost with the switch", receipt, stock)
	}
	undo := pantryStockInput(t, f, lid)
	undo.Action, undo.MovementID = "undo", store.String(booked["movement_id"])
	undone, err := f.app.Store.MutatePantryStock(f.ctx, f.identity, lid, undoKey, value.UUID(), undo)
	if err != nil {
		t.Fatal(err)
	}
	if receipt, stock = told(undoKey); receipt["kind"] != "undo" || receipt["movement_id"] != undone["movement_id"] || stock != "2.000000" {
		t.Fatal("receipt of an undo", receipt, stock)
	}
	// The server is still storing the request while its receipt is asked for and while the same request arrives once more.
	// Both wait for it. "No receipt" would be wrong a moment later, and the page takes a refusal that names a changed lot
	// for "not booked".
	slowKey, slow := value.UUID(), pantryStockInput(t, f, lid)
	holdCommits(t, f, "pantry.stock_operations", "NEW.request_key='"+slowKey+"'", "false")
	release, stored, seen, again := heldCommit(t, f), make(chan error, 1), make(chan store.Record, 1), make(chan store.Record, 1)
	go func() {
		_, err := f.app.Store.MutatePantryStock(f.ctx, f.identity, lid, slowKey, value.UUID(), slow)
		stored <- err
	}()
	waitForCommitHold(t, f)
	go func() {
		record, err := f.app.Store.PantryConsumptionView(f.ctx, f.identity, lid, slowKey)
		seen <- store.Record{"view": record, "error": err}
	}()
	go func() {
		record, err := f.app.Store.MutatePantryStock(f.ctx, f.identity, lid, slowKey, value.UUID(), slow)
		again <- store.Record{"receipt": record, "error": err}
	}()
	// The view asks for a shared lock, the repeat for the same one alone. The lock of the held commit does not count.
	for waiting := 0; waiting < 2; time.Sleep(20 * time.Millisecond) {
		select {
		case early := <-seen:
			t.Fatal("the view did not wait for the request", early)
		case early := <-again:
			t.Fatal("the repeat did not wait for the request", early)
		default:
		}
		if err = f.owner.QueryRow(f.ctx, "SELECT count(DISTINCT mode) FROM pg_locks WHERE locktype='advisory' AND NOT granted AND NOT (classid=0 AND objid=$1)", commitHoldLock).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
	}
	release()
	if err = <-stored; err != nil {
		t.Fatal(err)
	}
	answer, repeat := <-seen, <-again
	late, _ := answer["view"].(store.Record)
	receipt, _ = late["receipt"].(map[string]any)
	current, _ := late["lot"].(map[string]any)
	if answer["error"] != nil || receipt["kind"] != "consume" || receipt["stock_after"] != "1.000000" || current["stock"] != "1.000000" {
		t.Fatal("the receipt that was stored meanwhile is missing", answer)
	}
	if same, _ := repeat["receipt"].(store.Record); repeat["error"] != nil || same["movement_id"] != receipt["movement_id"] || same["stock_after"] != "1.000000" {
		t.Fatal("the repeat is not answered with that receipt", repeat)
	}
}

func TestPantryDailyPopulatedBarcodeUpgrade(t *testing.T) {
	f := newIntegrationFixture(t)
	if err := resetIntegrationSchemas(f.ctx, f.owner); err != nil {
		t.Fatal(err)
	}
	prior := map[string]uint{"core": 13, "pantry": 2, "recipes": 3, "shopping": 4, "mealplan": 2}
	for _, schema := range database.Schemas {
		if version, ok := prior[schema]; ok {
			migratePriorAuditSchema(t, f, schema, version)
		} else {
			migratePriorAuditSchema(t, f, schema)
		}
	}
	hid, uid := value.UUID(), value.UUID()
	if _, err := f.owner.Exec(f.ctx, "INSERT INTO core.households(id,name) VALUES($1,'Barcode upgrade')", hid); err != nil {
		t.Fatal(err)
	}
	if _, err := f.owner.Exec(f.ctx, "INSERT INTO core.users(id,username,display_name,password_hash) VALUES($1,'barcode-upgrade','Prior','fixture-no-login')", uid); err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{"001234", " 001234 ", "00000073", "two codes", ""} {
		if _, err := f.owner.Exec(f.ctx, "INSERT INTO pantry.products(household_id,name,unit_code,barcode,created_by) VALUES($1,'Prior product','piece',$2,$3)", hid, code, uid); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := database.Migrate(f.ctx, os.Getenv("HOUSEHOLD_TEST_OWNER_URL")); err != nil {
			t.Fatal(err)
		}
	}
	var aliases, retained, unknownDurations, operations int
	var exact string
	err := f.pool.QueryRow(f.ctx, `SELECT (SELECT count(*) FROM pantry.barcodes),(SELECT code FROM pantry.barcodes),
 (SELECT count(*) FROM pantry.products WHERE barcode IN('001234',' 001234 ','00000073','two codes','')),
 (SELECT count(*) FROM pantry.lots WHERE after_open_days IS NOT NULL),(SELECT count(*) FROM pantry.stock_operations)`).Scan(&aliases, &exact, &retained, &unknownDurations, &operations)
	if err != nil || aliases != 1 || exact != "00000073" || retained != 5 || unknownDurations != 0 || operations != 0 {
		t.Fatal("barcode upgrade lost legacy values or fabricated facts", aliases, exact, retained, unknownDurations, operations, err)
	}
	if err = database.Ready(f.ctx, f.pool); err != nil {
		t.Fatal(err)
	}
}

func TestPantryDailyDurableConsumptionAndUndo(t *testing.T) {
	f := newIntegrationFixture(t)
	product, lot := pantryFixture(t, f, "reviewed consumption")
	lid := store.String(lot["id"])
	auditCreate(t, f, "pantry", "stock_movements", store.Record{"lot_id": lid, "reason": "receive", "quantity_delta": "3"})
	pack, _ := auditCreate(t, f, "pantry", "packs", store.Record{"product_id": product["id"], "label": "500 g bag", "quantity": "500", "unit_code": "g"})
	auditCreate(t, f, "pantry", "barcodes", store.Record{"product_id": product["id"], "pack_id": pack["id"], "code": "0012345678905"})
	if found, err := f.app.Store.PantryBarcode(f.ctx, f.identity, "0012345678905"); err != nil || found["pack_id"] != pack["id"] || found["product_id"] != product["id"] {
		t.Fatal("local barcode identity", found, err)
	}
	in := pantryStockInput(t, f, lid)
	in.Mode, in.Quantity, in.PackID, in.PackVersion = "pack", "2", store.String(pack["id"]), store.Int(pack["version"])
	key := value.UUID()
	first, err := f.app.Store.MutatePantryStock(f.ctx, f.identity, lid, key, value.UUID(), in)
	if err != nil || first["quantity"] != "1.000000" || first["stock_after"] != "2.000000" {
		t.Fatal("exact pack consumption", first, err)
	}
	if _, err = f.pool.Exec(f.ctx, "UPDATE pantry.packs SET quantity=750 WHERE id=$1", pack["id"]); err != nil {
		t.Fatal(err)
	}
	if _, err = f.owner.Exec(f.ctx, "DELETE FROM core.idempotency_records"); err != nil {
		t.Fatal(err)
	}
	replay, err := f.app.Store.MutatePantryStock(f.ctx, f.identity, lid, key, value.UUID(), in)
	if err != nil || replay["id"] != first["id"] || replay["quantity"] != first["quantity"] {
		t.Fatal("durable retry reinterpreted changed pack", replay, err)
	}
	changed := in
	changed.Quantity = "1"
	if _, err = f.app.Store.MutatePantryStock(f.ctx, f.identity, lid, key, value.UUID(), changed); !errors.Is(err, store.ErrConflict) {
		t.Fatal("durable key accepted another amount", err)
	}
	if _, err = f.app.Store.MutatePantryStock(f.ctx, f.identity, lid, value.UUID(), value.UUID(), in); !errors.Is(err, store.ErrConflict) {
		t.Fatal("stale movement count accepted", err)
	}
	in = pantryStockInput(t, f, lid)
	in.Mode, in.Quantity, in.PackID, in.PackVersion = "pack", "1", store.String(pack["id"]), 2
	if second, err := f.app.Store.MutatePantryStock(f.ctx, f.identity, lid, value.UUID(), value.UUID(), in); err != nil || second["quantity"] != "0.750000" || second["stock_after"] != "1.250000" {
		t.Fatal("new pack version not reviewed independently", second, err)
	}
	undo := pantryStockInput(t, f, lid)
	undo.Action, undo.MovementID = "undo", store.String(first["movement_id"])
	undoKey := value.UUID()
	undone, err := f.app.Store.MutatePantryStock(f.ctx, f.identity, lid, undoKey, value.UUID(), undo)
	if err != nil || undone["quantity"] != "1.000000" || undone["stock_after"] != "2.250000" {
		t.Fatal("undo used changed pack rather than original movement", undone, err)
	}
	if repeated, err := f.app.Store.MutatePantryStock(f.ctx, f.identity, lid, undoKey, value.UUID(), undo); err != nil || repeated["id"] != undone["id"] {
		t.Fatal("undo replay", repeated, err)
	}
	undo = pantryStockInput(t, f, lid)
	undo.Action, undo.MovementID = "undo", store.String(first["movement_id"])
	if _, err = f.app.Store.MutatePantryStock(f.ctx, f.identity, lid, value.UUID(), value.UUID(), undo); !errors.Is(err, store.ErrConflict) {
		t.Fatal("second undo accepted", err)
	}
	view, err := f.app.Store.PantryConsumptionView(f.ctx, f.identity, lid, "")
	if err != nil || len(view["packs"].([]any)) != 1 || len(view["barcodes"].([]any)) != 1 || len(view["operations"].([]any)) != 3 {
		t.Fatal("bounded review bundle", view, err)
	}
	for _, statement := range []string{"UPDATE pantry.stock_operations SET kind='undo'", "DELETE FROM pantry.stock_operations", "TRUNCATE pantry.stock_operations"} {
		if _, err = f.pool.Exec(f.ctx, statement); err == nil {
			t.Fatal("runtime changed durable history", statement)
		}
	}
	if err = database.Ready(f.ctx, f.pool); err != nil {
		t.Fatal("new guard/readiness contract", err)
	}
}

func TestPantryDailyConcurrentReviewedConsumption(t *testing.T) {
	f := newIntegrationFixture(t)
	_, lot := pantryFixture(t, f, "reviewed concurrent")
	lid := store.String(lot["id"])
	auditCreate(t, f, "pantry", "stock_movements", store.Record{"lot_id": lid, "reason": "receive", "quantity_delta": "3"})
	in := pantryStockInput(t, f, lid)
	in.Mode = "half"
	start, results := make(chan struct{}), make(chan error, 8)
	for range 8 {
		go func() {
			<-start
			_, err := f.app.Store.MutatePantryStock(f.ctx, f.identity, lid, value.UUID(), value.UUID(), in)
			results <- err
		}()
	}
	close(start)
	success, conflicts := 0, 0
	for range 8 {
		if err := <-results; err == nil {
			success++
		} else if errors.Is(err, store.ErrConflict) {
			conflicts++
		} else {
			t.Fatal(err)
		}
	}
	current, err := f.app.Store.PantryLotState(f.ctx, f.identity, lid)
	if err != nil || success != 1 || conflicts != 7 || current["stock"] != "1.500000" || store.Int(current["movement_count"]) != 2 {
		t.Fatal("concurrent review changed amount or duplicated", current, success, conflicts, err)
	}
	in = pantryStockInput(t, f, lid)
	reader := shoppingTestMember(t, f, "stock-review-reader", "reader")
	if _, err = f.app.Store.MutatePantryStock(f.ctx, reader, lid, value.UUID(), value.UUID(), in); !errors.Is(err, store.ErrForbidden) {
		t.Fatal("reader wrote stock", err)
	}
	foreign := f.identity
	foreign.HouseholdID = value.UUID()
	if _, err = f.app.Store.PantryConsumptionView(f.ctx, foreign, lid, ""); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("foreign stock review disclosed", err)
	}
}

func TestPantryDailyTransferPreservesOpeningSource(t *testing.T) {
	f := newIntegrationFixture(t)
	product, lot := pantryFixture(t, f, "opening source")
	lid := store.String(lot["id"])
	if _, err := f.pool.Exec(f.ctx, "UPDATE pantry.lots SET opened_on='2026-10-25',after_open_days=2,after_open_source='manufacturer',after_open_note='Label on original pack' WHERE id=$1", lid); err != nil {
		t.Fatal(err)
	}
	auditCreate(t, f, "pantry", "stock_movements", store.Record{"lot_id": lid, "reason": "receive", "quantity_delta": "3"})
	destination, _ := auditCreate(t, f, "pantry", "locations", store.Record{"name": "Opened pack destination"})
	m, _ := f.app.Store.Module("pantry")
	e, _ := m.Entity("lots")
	current, err := f.app.Store.Get(f.ctx, f.identity, m, e, lid)
	if err != nil {
		t.Fatal(err)
	}
	input := auditMutation(t, f, "pantry", store.Record{"quantity": "1", "location_id": destination["id"]}, store.Int(current["version"]))
	if _, err = f.app.Store.Action(f.ctx, f.identity, m, e, lid, "transfer", value.UUID(), value.UUID(), input); err != nil {
		t.Fatal(err)
	}
	var copied string
	if err = f.pool.QueryRow(f.ctx, "SELECT id FROM pantry.lots WHERE household_id=$1 AND product_id=$2 AND location_id=$3", f.identity.HouseholdID, product["id"], destination["id"]).Scan(&copied); err != nil {
		t.Fatal(err)
	}
	for _, testID := range []string{lid, copied} {
		state, readErr := f.app.Store.PantryLotState(f.ctx, f.identity, testID)
		if readErr != nil || state["opened_on"] != "2026-10-25" || store.Int(state["after_open_days"]) != 2 || state["after_open_source"] != "manufacturer" || state["after_open_note"] != "Label on original pack" || state["opening_hint_on"] != "2026-10-27" {
			t.Fatal("transfer lost opening provenance", state, readErr)
		}
	}
}
