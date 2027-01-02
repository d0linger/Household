//go:build integration

package web

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"strings"
	"testing"
	"time"

	"household/internal/audit"
	"household/internal/auth"
	"household/internal/store"
	"household/internal/value"
)

type guidedLine struct {
	item store.Record       // without its list
	line store.CheckoutLine // without its position
}

// guidedList creates a list and ticks every position on it.
func guidedList(t *testing.T, f *integrationFixture, items ...store.Record) (string, []string) {
	t.Helper()
	list, _ := auditCreate(t, f, "shopping", "lists", store.Record{"name": "Guided purchase"})
	ids := make([]string, 0, len(items))
	for _, item := range items {
		data := store.Record{"list_id": list["id"], "quantity": "1", "unit_code": "piece"}
		maps.Copy(data, item)
		created, _ := auditCreate(t, f, "shopping", "items", data)
		guidedAction(t, f, "shopping", "items", created, "check", store.Record{"checked": true})
		ids = append(ids, store.String(created["id"]))
	}
	return store.String(list["id"]), ids
}

func guidedAction(t *testing.T, f *integrationFixture, mid, entity string, record store.Record, action string, data store.Record) {
	t.Helper()
	m, _ := f.app.Store.Module(mid)
	e, _ := m.Entity(entity)
	if _, err := f.app.Store.Action(f.ctx, f.identity, m, e, store.String(record["id"]), action, value.UUID(), value.UUID(), auditMutation(t, f, mid, data, store.Int(record["version"]))); err != nil {
		t.Fatal(err)
	}
}

func guidedPreview(t *testing.T, f *integrationFixture, id auth.Identity, list string) store.Record {
	t.Helper()
	preview, err := f.app.Store.ShoppingCheckoutPreview(f.ctx, id, list)
	if err != nil {
		t.Fatal(err)
	}
	return preview
}

func guidedPurchase(t *testing.T, f *integrationFixture, day string, lines ...guidedLine) {
	t.Helper()
	items := make([]store.Record, 0, len(lines))
	for _, line := range lines {
		items = append(items, line.item)
	}
	list, ids := guidedList(t, f, items...)
	in := store.CheckoutInput{Generation: f.app.Store.States()["shopping"].Generation, PantryGeneration: f.app.Store.States()["pantry"].Generation,
		Fingerprint: store.String(guidedPreview(t, f, f.identity, list)["fingerprint"]), ReceivedOn: day}
	for n, line := range lines {
		line.line.ItemID = ids[n]
		in.Lines = append(in.Lines, line.line)
	}
	if _, err := f.app.Store.CheckoutShopping(f.ctx, f.identity, list, value.UUID(), value.UUID(), in); err != nil {
		t.Fatal(err)
	}
}

// guidedSuggestion previews a new list with one position.
func guidedSuggestion(t *testing.T, f *integrationFixture, item store.Record) *store.CheckoutSuggestion {
	t.Helper()
	list, ids := guidedList(t, f, item)
	preview := guidedPreview(t, f, f.identity, list)
	if preview["suggestions_unavailable"] != nil {
		t.Fatal("suggestions failed")
	}
	suggestion, ok := preview["suggestions"].(map[string]store.CheckoutSuggestion)[ids[0]]
	if !ok {
		return nil
	}
	return &suggestion
}

func TestShoppingCheckoutSuggestionsFollowEarlierPurchases(t *testing.T) {
	f := newIntegrationFixture(t)
	create := func(mid, entity string, data store.Record) store.Record {
		t.Helper()
		record, _ := auditCreate(t, f, mid, entity, data)
		return record
	}
	pantry := func(name string) store.Record {
		return create("pantry", "products", store.Record{"name": name, "unit_code": "g"})
	}
	place := func(name string) store.Record { return create("pantry", "locations", store.Record{"name": name}) }
	variant := func(name string) store.Record {
		return create("shopping", "products", store.Record{"name": name, "pack_quantity": "500", "pack_unit": "g"})
	}
	into := func(product, place store.Record) store.CheckoutLine {
		return store.CheckoutLine{Decision: "store", Quantity: "1.5", Unit: "kg",
			ProductID: store.String(product["id"]), ProductVersion: store.Int(product["version"]), LocationID: store.String(place["id"]), LocationVersion: store.Int(place["version"])}
	}
	onlyBought := store.CheckoutLine{Decision: "no_stock", Quantity: "2", Unit: "piece"}
	stored := func(source, day string, product, place store.Record) *store.CheckoutSuggestion {
		s := &store.CheckoutSuggestion{Source: source, Decision: "store", LastOn: day, Quantity: "1.500000", Unit: "kg",
			Product: &store.CheckoutPantryProduct{ID: store.String(product["id"]), Name: store.String(product["name"]), Unit: "g", Version: store.Int(product["version"])}}
		if place != nil {
			s.Location = &store.CheckoutPantryPlace{ID: store.String(place["id"]), Name: store.String(place["name"]), Version: store.Int(place["version"])}
		}
		return s
	}
	expect := func(t *testing.T, item store.Record, want *store.CheckoutSuggestion) {
		t.Helper()
		if got := guidedSuggestion(t, f, item); !reflect.DeepEqual(got, want) {
			gotJSON, _ := json.Marshal(got)
			wantJSON, _ := json.Marshal(want)
			t.Fatalf("position %v:\n got %s\nwant %s", item["name"], gotJSON, wantJSON)
		}
	}
	shelf, cellar := place("Shelf"), place("Cellar")
	milk := pantry("Pantry milk")

	t.Run("nothing known", func(t *testing.T) {
		expect(t, store.Record{"name": "Salt"}, nil)
	})

	// The purchase that several cases refer to. Every case also runs alone.
	dated := into(milk, shelf)
	dated.UseBy = "2026-02-10"
	guidedPurchase(t, f, "2026-02-02", guidedLine{store.Record{"name": "Milk"}, dated}, guidedLine{store.Record{"name": "Paper"}, onlyBought})

	t.Run("same variant under another name", func(t *testing.T) {
		oats, pack := pantry("Pantry oats"), variant("Oats pack")
		line := into(oats, shelf)
		line.BestBefore = "2027-03-01"
		guidedPurchase(t, f, "2026-02-01", guidedLine{store.Record{"name": "Oats", "product_id": pack["id"]}, line})
		want := stored("product", "2026-02-01", oats, shelf)
		want.BestBefore = true
		expect(t, store.Record{"name": "Breakfast", "product_id": pack["id"]}, want)
		// Name and variant both lead to the same line, which still counts once.
		expect(t, store.Record{"name": "Oats", "product_id": pack["id"]}, want)
	})
	t.Run("same name in other letters, not a similar one", func(t *testing.T) {
		want := stored("name", "2026-02-02", milk, shelf)
		want.UseBy = true
		expect(t, store.Record{"name": "MILK"}, want)
		expect(t, store.Record{"name": "Milk 3.5 %"}, nil)
	})
	t.Run("a name that stood for two products", func(t *testing.T) {
		gouda, feta := pantry("Gouda"), pantry("Feta")
		guidedPurchase(t, f, "2026-02-03", guidedLine{store.Record{"name": "Cheese"}, into(gouda, shelf)})
		guidedPurchase(t, f, "2026-02-04", guidedLine{store.Record{"name": "Cheese"}, into(feta, shelf)})
		expect(t, store.Record{"name": "Cheese"}, nil)
		for range 4 {
			guidedPurchase(t, f, "2026-02-05", guidedLine{store.Record{"name": "Cheese"}, into(feta, cellar)})
		}
		expect(t, store.Record{"name": "Cheese"}, stored("name", "2026-02-05", feta, cellar))
	})
	t.Run("a replacement speaks only for itself", func(t *testing.T) {
		margarine, planned, actual := pantry("Margarine"), variant("Planned butter"), variant("Actual margarine")
		replaced := store.Record{"name": "Butter", "product_id": planned["id"], "replacement_product_id": actual["id"], "availability": "substituted"}
		guidedPurchase(t, f, "2026-02-06", guidedLine{replaced, into(margarine, shelf)})
		expect(t, store.Record{"name": "Butter"}, nil)
		expect(t, store.Record{"name": "Butter", "product_id": planned["id"]}, nil)
		want := stored("product", "2026-02-06", margarine, shelf)
		expect(t, store.Record{"name": "Spread", "product_id": actual["id"]}, want)
		expect(t, replaced, want)
	})
	t.Run("a replaced position does not use its planned name", func(t *testing.T) {
		planned, actual := variant("Planned bread"), variant("Actual bread")
		guidedPurchase(t, f, "2026-02-07", guidedLine{store.Record{"name": "Bread"}, into(pantry("Bread"), shelf)})
		expect(t, store.Record{"name": "Bread", "product_id": planned["id"], "replacement_product_id": actual["id"], "availability": "substituted"}, nil)
	})
	t.Run("another variant of the same name", func(t *testing.T) {
		noodles, first, second := pantry("Noodles"), variant("Noodles fine"), variant("Noodles wide")
		guidedPurchase(t, f, "2026-02-08", guidedLine{store.Record{"name": "Noodles", "product_id": first["id"]}, into(noodles, shelf)})
		expect(t, store.Record{"name": "Noodles", "product_id": second["id"]}, nil)
		expect(t, store.Record{"name": "Noodles"}, stored("name", "2026-02-08", noodles, shelf))
	})
	t.Run("only bought last time", func(t *testing.T) {
		expect(t, store.Record{"name": "Paper"}, &store.CheckoutSuggestion{Source: "name", Decision: "no_stock", LastOn: "2026-02-02", Quantity: "2.000000", Unit: "piece"})
	})
	t.Run("several places", func(t *testing.T) {
		flour, pack := pantry("Flour"), variant("Flour pack")
		guidedPurchase(t, f, "2026-02-10", guidedLine{store.Record{"name": "Flour for cake", "product_id": pack["id"]}, into(flour, shelf)},
			guidedLine{store.Record{"name": "Flour for bread", "product_id": pack["id"]}, into(flour, cellar)})
		want := stored("product", "2026-02-10", flour, nil)
		want.Quantity, want.Unit = "", ""
		expect(t, store.Record{"name": "Flour", "product_id": pack["id"]}, want)
	})
	t.Run("archived destinations", func(t *testing.T) {
		honey, rice, pasta, attic := pantry("Honey"), pantry("Rice"), pantry("Pasta"), place("Attic")
		guidedPurchase(t, f, "2026-02-11", guidedLine{store.Record{"name": "Honey"}, into(honey, shelf)},
			guidedLine{store.Record{"name": "Rice"}, into(rice, attic)}, guidedLine{store.Record{"name": "Pasta"}, into(pasta, attic)},
			guidedLine{store.Record{"name": "Honey jars"}, into(honey, shelf)}, guidedLine{store.Record{"name": "Honey jars"}, into(honey, shelf)})
		for _, later := range []store.Record{shelf, cellar} {
			create("pantry", "lots", store.Record{"product_id": rice["id"], "location_id": later["id"], "received_on": "2026-02-12", "notes": "Later batch"})
		}
		guidedSet(t, f, "pantry.products", "archived_at=now()", honey["id"])
		guidedSet(t, f, "pantry.locations", "archived_at=now()", attic["id"])
		expect(t, store.Record{"name": "Honey"}, &store.CheckoutSuggestion{Source: "name", LastOn: "2026-02-11", Quantity: "1.500000", Unit: "kg"})
		expect(t, store.Record{"name": "Honey jars"}, nil) // two amounts and no product left: nothing to suggest
		expect(t, store.Record{"name": "Rice"}, stored("name", "2026-02-11", rice, cellar))
		expect(t, store.Record{"name": "Pasta"}, stored("name", "2026-02-11", pasta, nil))
	})
	t.Run("only ticked and available positions, and only for writers", func(t *testing.T) {
		list, ids := guidedList(t, f, store.Record{"name": "Milk"}, store.Record{"name": "Milk"})
		auditCreate(t, f, "shopping", "items", store.Record{"list_id": list, "name": "Milk"})
		// An unavailable position cannot be ticked; older lists can still hold one.
		guidedSet(t, f, "shopping.items", "availability='unavailable'", ids[1])
		writer := guidedPreview(t, f, f.identity, list)
		suggestions := writer["suggestions"].(map[string]store.CheckoutSuggestion)
		if _, known := suggestions[ids[0]]; !known || len(suggestions) != 1 || len(writer["order"].([]string)) != 3 {
			t.Fatalf("wrong positions have a suggestion: %+v in %v", suggestions, writer["order"])
		}
		if writer["pantry_generation"] != f.app.Store.States()["pantry"].Generation {
			t.Fatal("suggestions do not name the pantry data they refer to", writer["pantry_generation"])
		}
		reader := f.identity
		reader.Role = "reader"
		got := guidedPreview(t, f, reader, list)
		for _, key := range []string{"suggestions", "pantry_generation", "suggestions_unavailable"} {
			if _, present := got[key]; present {
				t.Errorf("a reader received %s", key)
			}
		}
		if got["fingerprint"] != writer["fingerprint"] || !reflect.DeepEqual(got["order"], writer["order"]) {
			t.Error("a reader sees another comparison")
		}
		foreign := f.identity
		foreign.HouseholdID = value.UUID()
		if _, err := f.app.Store.ShoppingCheckoutPreview(f.ctx, foreign, list); !errors.Is(err, store.ErrNotFound) {
			t.Error("another household's identity read the comparison", err)
		}
	})
	t.Run("saved purchases hold no suggestion", func(t *testing.T) {
		var purchases, mixed int
		if err := f.pool.QueryRow(f.ctx, `SELECT count(*) FILTER(WHERE snapshot->'source' ? 'items'),
 count(*) FILTER(WHERE snapshot->'source' ?| ARRAY['order','suggestions','pantry_generation','suggestions_unavailable']) FROM shopping.checkouts`).Scan(&purchases, &mixed); err != nil || purchases == 0 || mixed != 0 {
			t.Fatal(purchases, mixed, err)
		}
	})
	t.Run("pantry switched off", func(t *testing.T) {
		if err := f.app.Store.SetModule(f.ctx, f.identity, "pantry", false, f.app.Store.States()["pantry"].Version, value.UUID()); err != nil {
			t.Fatal(err)
		}
		expect(t, store.Record{"name": "Milk"}, &store.CheckoutSuggestion{Source: "name", LastOn: "2026-02-02", Quantity: "1.500000", Unit: "kg"})
		expect(t, store.Record{"name": "Paper"}, &store.CheckoutSuggestion{Source: "name", Decision: "no_stock", LastOn: "2026-02-02", Quantity: "2.000000", Unit: "piece"})
		list, _ := guidedList(t, f, store.Record{"name": "Milk"})
		if got := guidedPreview(t, f, f.identity, list)["pantry_generation"]; got != int64(0) {
			t.Fatal("a switched-off pantry still offers destinations", got)
		}
	})
}

// guidedSet brings a record into a state that the app itself refuses or no longer creates.
func guidedSet(t *testing.T, f *integrationFixture, table, change string, id any) {
	t.Helper()
	ctx := audit.WithRequest(audit.WithActor(f.ctx, f.identity.UserID, f.identity.HouseholdID), value.UUID())
	if tag, err := audit.Exec(ctx, f.owner, "UPDATE "+table+" SET "+change+",version=version+1 WHERE id=$1", id); err != nil || tag.RowsAffected() != 1 {
		t.Fatal(table, change, tag, err)
	}
}

func TestShoppingCheckoutSuggestionsFollowAnActiveMealPlanNeed(t *testing.T) {
	f, ids, _, _, _, list, in := planningCheckoutFixture(t, "store", "0.2", false)
	line := in.Lines[0]
	suggestion := func() (store.CheckoutSuggestion, bool) {
		t.Helper()
		preview := guidedPreview(t, f, f.identity, list)
		if preview["suggestions_unavailable"] != nil || preview["fingerprint"] != in.Fingerprint {
			t.Fatal("meal plan changed the reviewed comparison")
		}
		s, ok := preview["suggestions"].(map[string]store.CheckoutSuggestion)[line.ItemID]
		return s, ok
	}
	got, ok := suggestion()
	if !ok || got.Source != "plan" || got.Decision != "store" || got.LastOn != "" || got.Quantity != "" ||
		got.Product == nil || got.Product.ID != line.ProductID || got.Location == nil || got.Location.ID != line.LocationID {
		t.Fatalf("the planned product was not suggested: %+v", got)
	}
	// The last purchase under this name was not stored. The plan still decides.
	name := guidedPreview(t, f, f.identity, list)["items"].([]store.Record)[0]["name"]
	guidedPurchase(t, f, "2026-02-01", guidedLine{store.Record{"name": name}, store.CheckoutLine{Decision: "no_stock", Quantity: "2", Unit: "piece"}})
	if again, found := suggestion(); !found || !reflect.DeepEqual(again, got) {
		t.Fatalf("an earlier purchase overruled the plan: %+v", again)
	}
	// Each of these leaves the need without a say, and that purchase decides. The
	// fixture sets the state itself; reaching it through the planner is covered by
	// the planning tests. The triggers need no way back: every fixture drops all
	// schemas and migrates them anew.
	if _, err := f.owner.Exec(f.ctx, "ALTER TABLE core.planning_purchase_requirements DISABLE TRIGGER USER"); err != nil {
		t.Fatal(err)
	}
	for _, change := range []struct{ name, apply, undo string }{
		{"waiting for a review", "review_reason='unresolved_checkout'", "review_reason=''"},
		{"replaced shopping data", "shopping_generation=shopping_generation+1", "shopping_generation=shopping_generation-1"},
		{"replaced pantry data", "pantry_generation=pantry_generation+1", "pantry_generation=pantry_generation-1"},
	} {
		if _, err := f.owner.Exec(f.ctx, "UPDATE core.planning_purchase_requirements SET "+change.apply+" WHERE id=$1", ids[0]); err != nil {
			t.Fatal(change.name, err)
		}
		if s, found := suggestion(); !found || s.Source != "name" || s.Decision != "no_stock" {
			t.Errorf("%s: suggested %+v", change.name, s)
		}
		if _, err := f.owner.Exec(f.ctx, "UPDATE core.planning_purchase_requirements SET "+change.undo+" WHERE id=$1", ids[0]); err != nil {
			t.Fatal(change.name, err)
		}
	}
	if s, found := suggestion(); !found || s.Source != "plan" {
		t.Fatal("restored need is no longer suggested")
	}
	// The plan names the product. Its newest purchase, under whatever name, tells the rest.
	cellar, _ := auditCreate(t, f, "pantry", "locations", store.Record{"name": "Cellar"})
	for _, past := range []struct{ day, quantity, place string }{{"2026-02-02", "1", line.LocationID}, {"2026-02-03", "3", store.String(cellar["id"])}} {
		guidedPurchase(t, f, past.day, guidedLine{store.Record{"name": "Bought without the plan"}, store.CheckoutLine{Decision: "store", Quantity: past.quantity, Unit: line.Unit,
			ProductID: line.ProductID, ProductVersion: line.ProductVersion, LocationID: past.place, LocationVersion: 1}})
	}
	if s, found := suggestion(); !found || s.Source != "plan" || s.LastOn != "2026-02-03" || s.Quantity != "3.000000" || s.Unit != line.Unit ||
		s.Product == nil || s.Product.ID != line.ProductID || s.Location == nil || s.Location.ID != store.String(cellar["id"]) {
		t.Errorf("the planned product does not follow its newest purchase: %+v", s)
	}
	// Archiving the product leaves the need as it is, but nobody can choose it anymore.
	guidedSet(t, f, "pantry.products", "archived_at=now()", line.ProductID)
	if s, found := suggestion(); !found || s.Source != "name" || s.Decision != "no_stock" {
		t.Errorf("archived planned product: suggested %+v", s)
	}
}

// The planner itself writes and accepts the position here, so the test also proves
// that the receipt it leaves is the one the suggestion is compared with.
func TestShoppingCheckoutSuggestionsNeedThePositionThePlanWrote(t *testing.T) {
	f, pid, mid, cid, _, product := planningBindingFixture(t)
	bindPlanningIngredients(t, f, pid, mid, cid, product)
	created, _ := auditCreate(t, f, "shopping", "lists", store.Record{"name": "Planned purchase"})
	variant, _ := auditCreate(t, f, "shopping", "products", store.Record{"name": "Something else", "pack_quantity": "1", "pack_unit": "kg"})
	list, selected := store.String(created["id"]), []store.PlanningPurchaseSelection{{PlanID: pid, MealIDs: []string{mid}}}
	m, _ := f.app.Store.Module("shopping")
	e, _ := m.Entity("items")
	sync := func(in store.PlanningPurchaseInput) {
		t.Helper()
		if _, err := f.app.Store.SyncPlanningPurchases(f.ctx, f.identity, value.UUID(), value.UUID(), in); err != nil {
			t.Fatal(err)
		}
	}
	position := func() store.Record {
		t.Helper()
		return guidedPreview(t, f, f.identity, list)["items"].([]store.Record)[0]
	}
	edit := func(change store.Record) {
		t.Helper()
		item := position()
		if _, err := f.app.Store.Write(f.ctx, f.identity, m, e, store.String(item["id"]), value.UUID(), value.UUID(), auditMutation(t, f, "shopping", change, store.Int(item["version"]))); err != nil {
			t.Fatal(change, err)
		}
	}
	tick := func(checked bool) {
		t.Helper()
		guidedAction(t, f, "shopping", "items", position(), "check", store.Record{"checked": checked})
	}
	expect := func(state string, planned bool) {
		t.Helper()
		preview := guidedPreview(t, f, f.identity, list)
		if preview["suggestions_unavailable"] != nil {
			t.Fatal(state, "suggestions failed")
		}
		s, found := preview["suggestions"].(map[string]store.CheckoutSuggestion)[store.String(position()["id"])]
		if found != planned || planned && (s.Source != "plan" || s.Product == nil || s.Product.ID != store.String(product["id"])) {
			t.Errorf("%s: suggested %+v, planned %t", state, s, planned)
		}
	}
	in, _ := reviewedPurchaseInput(t, f, selected, list)
	sync(in)
	name := store.String(position()["name"])
	tick(true)
	expect("as the plan wrote it", true)
	for _, step := range []struct {
		state   string
		change  store.Record
		planned bool
	}{
		{"another amount and note", store.Record{"quantity": "3", "note": "The large one"}, true},
		{"another spelling of the same name", store.Record{"name": " " + strings.ToUpper(name)}, true},
		{"another name", store.Record{"name": "Something else"}, false},
		{"the name it had", store.Record{"name": name}, true},
		{"a variant chosen by hand", store.Record{"product_id": variant["id"]}, false},
		{"no variant anymore", store.Record{"product_id": nil}, true},
	} {
		edit(step.change)
		expect(step.state, step.planned)
	}
	// Accepting the changed position in the planner says that it still covers the need.
	edit(store.Record{"name": "Something else", "product_id": variant["id"]})
	expect("changed for good", false)
	tick(false)
	_, blocked := reviewedPurchaseInput(t, f, selected, list)
	in, reviewed := reviewedPurchaseDecisionInput(t, f, selected, purchaseDecisions(t, blocked), list)
	if blocked.Ready || !reviewed.Ready {
		t.Fatal("the planner did not ask about the changed position", blocked, reviewed)
	}
	sync(in)
	tick(true)
	expect("accepted in the planner", true)
	edit(store.Record{"name": name, "product_id": nil})
	expect("changed again after that", false)
}

func TestShoppingCheckoutOrderMatchesTheListPage(t *testing.T) {
	f := newIntegrationFixture(t)
	shop, _ := auditCreate(t, f, "shopping", "stores", store.Record{"name": "Market"})
	other, _ := auditCreate(t, f, "shopping", "stores", store.Record{"name": "Another market with the same aisles"})
	for _, aisle := range []store.Record{{"store_id": shop["id"], "name": "Dairy", "sort_order": "1"}, {"store_id": shop["id"], "name": "Bakery", "sort_order": "2"},
		{"store_id": other["id"], "name": "Dairy", "sort_order": "4"}, {"store_id": other["id"], "name": "Bakery", "sort_order": "3"}} {
		auditCreate(t, f, "shopping", "aisles", aisle)
	}
	list, _ := auditCreate(t, f, "shopping", "lists", store.Record{"name": "Ordered", "store_id": shop["id"]})
	for _, item := range []store.Record{{"name": "Zucchini", "group_name": "Vegetables"}, {"name": "Apples", "group_name": "Fruit"}, {"name": "Rolls", "group_name": "bakery"},
		{"name": "Milk", "group_name": "Dairy", "sort_order": "2"}, {"name": "Yoghurt", "group_name": "Dairy", "sort_order": "1"}, {"name": "Butter", "group_name": "Dairy", "sort_order": "2"}, {"name": "Candles"}} {
		item["list_id"] = list["id"]
		auditCreate(t, f, "shopping", "items", item)
	}
	rows, err := f.pool.Query(f.ctx, "SELECT board.item->>'id',board.item->>'name' FROM ("+shoppingBoardQuery+") board(item,created,aisle,grouping,label)",
		f.identity.HouseholdID, list["id"], nil, "", 0, "", 0, "", f.app.Store.States()["shopping"].Generation, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	want, names := []string{}, []string{}
	for rows.Next() {
		var id, name string
		if err = rows.Scan(&id, &name); err != nil {
			t.Fatal(err)
		}
		want, names = append(want, id), append(names, name)
	}
	if err = rows.Err(); err != nil || !reflect.DeepEqual(names, []string{"Yoghurt", "Butter", "Milk", "Rolls", "Candles", "Apples", "Zucchini"}) {
		t.Fatal("the list page itself is ordered differently", names, err)
	}
	if got := guidedPreview(t, f, f.identity, store.String(list["id"]))["order"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("checkout follows another order:\n got %v\nwant %v", got, want)
	}
}

func TestShoppingCheckoutWorksWithoutItsSuggestions(t *testing.T) {
	f := newIntegrationFixture(t)
	guidedPurchase(t, f, "2026-02-01", guidedLine{store.Record{"name": "Milk"}, store.CheckoutLine{Decision: "no_stock", Quantity: "1", Unit: "l"}})
	list, ids := guidedList(t, f, store.Record{"name": "Milk"})
	complete := guidedPreview(t, f, f.identity, list)
	if len(complete["suggestions"].(map[string]store.CheckoutSuggestion)) != 1 {
		t.Fatal("fixture has no suggestion to lose")
	}
	lock, err := f.owner.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Rollback(context.WithoutCancel(f.ctx)) }()
	if _, err = lock.Exec(f.ctx, "LOCK TABLE core.planning_purchase_requirements IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	// The lock is held until the preview is there, so only the time limit can end the wait.
	ctx, cancel := context.WithTimeout(f.ctx, 20*time.Second)
	defer cancel()
	got, err := f.app.Store.ShoppingCheckoutPreview(ctx, f.identity, list)
	if err != nil {
		t.Fatal("blocked suggestions took the comparison with them", err)
	}
	if err = lock.Rollback(f.ctx); err != nil {
		t.Fatal(err)
	}
	if got["suggestions_unavailable"] != true || got["suggestions"] != nil || got["pantry_generation"] != nil {
		t.Fatal("blocked suggestions are not reported", got["suggestions_unavailable"], got["suggestions"])
	}
	for _, key := range []string{"list", "items", "fingerprint", "today", "order"} {
		if !reflect.DeepEqual(got[key], complete[key]) {
			t.Errorf("%s differs without suggestions", key)
		}
	}
	in := store.CheckoutInput{Generation: f.app.Store.States()["shopping"].Generation, Fingerprint: store.String(got["fingerprint"]), ReceivedOn: "2026-02-02",
		Lines: []store.CheckoutLine{{ItemID: ids[0], Decision: "no_stock", Quantity: "1", Unit: "l"}}}
	if _, err = f.app.Store.CheckoutShopping(f.ctx, f.identity, list, value.UUID(), value.UUID(), in); err != nil {
		t.Fatal("purchase cannot be completed", err)
	}
}

func TestShoppingCheckoutSuggestionsReadABoundedHistory(t *testing.T) {
	f := newIntegrationFixture(t)
	historic := func(name string, daysAgo, padding int) { // without a name also without lines
		t.Helper()
		ctx := audit.WithRequest(audit.WithActor(f.ctx, f.identity.UserID, f.identity.HouseholdID), value.UUID())
		if _, err := audit.Exec(ctx, f.owner, `WITH list AS (INSERT INTO shopping.lists(household_id,name,archived_at,created_by) VALUES($1::uuid,'Historic purchase',now(),$2) RETURNING id)
 INSERT INTO shopping.checkouts(household_id,list_id,request_hash,item_count,snapshot,created_by,created_at)
 SELECT $1::uuid,id,decode(repeat('ab',32),'hex'),1,CASE WHEN $3::text='' THEN '{}'::jsonb ELSE jsonb_build_object('received_on','2026-01-01','padding',repeat('x',$5::integer),
 'source',jsonb_build_object('items',jsonb_build_array(jsonb_build_object('id',$1::text,'name',$3::text,'product_id',null))),
 'lines',jsonb_build_array(jsonb_build_object('item_id',$1::text,'name',$3::text,'decision','no_stock','quantity','2','unit','piece'))) END,
 $2,now()-make_interval(days=>$4::integer) FROM list`, f.identity.HouseholdID, f.identity.UserID, name, daysAgo, padding); err != nil {
			t.Fatal(err)
		}
	}
	known := func(name string) bool { t.Helper(); return guidedSuggestion(t, f, store.Record{"name": name}) != nil }
	expect := func(name string, want bool) {
		t.Helper()
		if known(name) != want {
			t.Fatalf("%s: suggested=%v, want %v", name, !want, want)
		}
	}
	historic("Oldest", 9, 0)
	historic("", 8, 0) // an unreadable purchase is no evidence and hides no older one
	historic("Latest", 1, 0)
	expect("Latest", true)
	expect("Oldest", true)

	// Four purchases of 3.9 million bytes fit 16 MiB, the fifth does not. What is
	// older than the first one left out stays out too, however small it is.
	historic("Sixth", 7, 0)
	for n, name := range []string{"First", "Second", "Third", "Fourth", "Fifth"} {
		historic(name, n+2, 3_900_000)
	}
	expect("First", true)
	expect("Fourth", true)
	expect("Fifth", false)
	expect("Sixth", false)

	// "First" is the second newest purchase, so 62 newer ones still leave it within 64.
	for range 62 {
		historic("Newer", 0, 0)
	}
	expect("First", true)
	historic("Newer", 0, 0)
	expect("First", false)
	expect("Newer", true)
}
