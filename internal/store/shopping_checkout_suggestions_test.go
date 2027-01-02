package store

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"testing/synctest"
	"time"

	"household/internal/auth"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// stalledTx is a connection that stopped answering once the comparison was read.
type stalledTx struct{ pgx.Tx }

func (stalledTx) Begin(context.Context) (pgx.Tx, error) { return stalledTx{}, nil }
func (stalledTx) Rollback(context.Context) error        { return nil }
func (stalledTx) Exec(ctx context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	<-ctx.Done()
	return pgconn.CommandTag{}, ctx.Err()
}

func TestGuideCheckoutGivesUpAStalledConnection(t *testing.T) {
	for role, want := range map[string]Record{
		"editor": {"fingerprint": "kept", "suggestions_unavailable": true},
		"reader": {"fingerprint": "kept"}, // who gets no suggestions misses none
	} {
		t.Run(role, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				source, began := Record{"fingerprint": "kept"}, time.Now()
				guideCheckout(t.Context(), stalledTx{}, auth.Identity{Role: role}, source)
				if waited := time.Since(began); waited != checkoutGuideTime+checkoutGuideGrace {
					t.Errorf("the comparison waited %s for its suggestions", waited)
				}
				if !reflect.DeepEqual(source, want) {
					t.Errorf("got %v, want %v", source, want)
				}
			})
		})
	}
}

func TestCheckoutWantFollowsOnlyUnambiguousPurchases(t *testing.T) {
	type past struct {
		checkout int
		product  string
		replaced bool
		stock    string // empty: bought without storing
	}
	for _, test := range []struct {
		name          string
		product       string
		replaced      bool // the position itself was replaced
		past          []past
		source, stock string
		lines         int
	}{
		{name: "nothing bought before"},
		{name: "newest purchase of the variant", product: "v", past: []past{{1, "v", false, "B"}, {2, "v", false, "A"}}, source: "product", stock: "B", lines: 1},
		{name: "variant stored as two products at once", product: "v", past: []past{{1, "v", false, "A"}, {1, "v", false, "B"}}},
		{name: "one of two lines stored", product: "v", past: []past{{1, "v", false, "A"}, {1, "v", false, ""}}, source: "product", stock: "A", lines: 2},
		{name: "variant beats the name", product: "v", past: []past{{1, "", false, "B"}, {2, "v", false, "A"}}, source: "product", stock: "A", lines: 1},
		{name: "same name", past: []past{{1, "", false, "A"}}, source: "name", stock: "A", lines: 1},
		{name: "name stored as two products", past: []past{{1, "", false, "A"}, {2, "", false, "B"}}},
		{name: "older purchase without storing does not object", past: []past{{1, "", false, "A"}, {2, "", false, ""}}, source: "name", stock: "A", lines: 1},
		{name: "last time only bought", past: []past{{1, "", false, ""}, {2, "", false, "A"}}, source: "name", lines: 1},
		{name: "fifth purchase still objects", past: []past{{1, "", false, "A"}, {2, "", false, "A"}, {3, "", false, "A"}, {4, "", false, "A"}, {5, "", false, "B"}}},
		{name: "sixth purchase no longer counts", past: []past{{1, "", false, "A"}, {2, "", false, "A"}, {3, "", false, "A"}, {4, "", false, "A"}, {5, "", false, "A"}, {6, "", false, "B"}}, source: "name", stock: "A", lines: 1},
		{name: "two lines of one purchase count once", past: []past{{1, "", false, "A"}, {1, "", false, "A"}, {2, "", false, "A"}, {3, "", false, "A"}, {4, "", false, "A"}, {5, "", false, "B"}}},
		{name: "a replacement does not explain the planned name", past: []past{{1, "r", true, "B"}}},
		{name: "a replacement does not hide the purchase before it", past: []past{{1, "r", true, "B"}, {2, "", false, "A"}}, source: "name", stock: "A", lines: 1},
		{name: "another variant says nothing", product: "v", past: []past{{1, "w", false, "B"}}},
		{name: "without a variant every purchase of the name counts", past: []past{{1, "w", false, "B"}}, source: "name", stock: "B", lines: 1},
		{name: "a replaced position follows its replacement", product: "r", replaced: true, past: []past{{1, "", false, "A"}, {2, "r", true, "B"}}, source: "product", stock: "B", lines: 1},
		{name: "a replaced position never follows the planned name", product: "r", replaced: true, past: []past{{1, "", false, "A"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			want := &checkoutWant{product: test.product, name: "milk"}
			if test.replaced {
				want.name = ""
			}
			for _, p := range test.past {
				want.add(p.product, "milk", p.replaced, checkoutPurchase{checkout: p.checkout, stock: p.stock})
			}
			source, purchases := want.follow()
			stock, _ := oneOf(purchases, checkoutPurchase.stockID)
			if source != test.source || stock != test.stock || len(purchases) != test.lines {
				t.Fatalf("got %q/%q with %d lines, want %q/%q with %d", source, stock, len(purchases), test.source, test.stock, test.lines)
			}
		})
	}
}

func TestCheckoutWantComparesWholeNames(t *testing.T) {
	want := &checkoutWant{name: checkoutName(" Crème Fraîche ")}
	for _, name := range []string{"crème fraîche light", "crème", "creme fraiche", ""} {
		want.add("", checkoutName(name), false, checkoutPurchase{checkout: 1, stock: "A"})
	}
	if len(want.named) != 0 {
		t.Fatal("a similar name was taken for the same one", want.named)
	}
	want.add("", checkoutName("CRÈME FRAÎCHE"), false, checkoutPurchase{checkout: 1, stock: "A"})
	if len(want.named) != 1 {
		t.Fatal("upper and lower case made a different name")
	}
	for lower, upper := range map[string]string{"weißer grieß": "WEIẞER GRIEẞ", "ψωμί ολικής": "ΨΩΜΊ ΟΛΙΚΉΣ"} {
		if checkoutName(lower) != checkoutName(upper) {
			t.Errorf("%s and %s differ in case only", lower, upper)
		}
	}
}

func TestWantedCheckoutItemsAreOnlyPurchasedPositions(t *testing.T) {
	wants := wantedCheckoutItems([]Record{
		{"id": "open", "name": "Milk", "checked_at": nil, "availability": "planned"},
		{"id": "missing", "name": "Milk", "checked_at": "2026-01-01T10:00:00Z", "availability": "unavailable"},
		{"id": "bought", "name": " Milk ", "checked_at": "2026-01-01T10:00:00Z", "availability": "planned", "product_id": "p"},
		{"id": "replaced", "name": "Milk", "checked_at": "2026-01-01T10:00:00Z", "availability": "substituted", "product_id": "p", "replacement_product_id": "r"},
	})
	if len(wants) != 2 {
		t.Fatalf("got %d positions, want the two bought ones", len(wants))
	}
	if got := *wants[0]; !reflect.DeepEqual(got, checkoutWant{item: "bought", product: "p", name: "milk"}) {
		t.Fatalf("wrong position %+v", got)
	}
	if got := *wants[1]; !reflect.DeepEqual(got, checkoutWant{item: "replaced", product: "r"}) {
		t.Fatalf("a replaced position kept what was planned: %+v", got)
	}
}

func TestCheckoutHistoryUsesOnlyCompleteLines(t *testing.T) {
	const product, place = "00000000-0000-4000-8000-00000000000a", "00000000-0000-4000-8000-00000000000b"
	var history checkoutHistory
	if err := json.Unmarshal([]byte(`{"day":"2026-03-29","items":[
 {"id":"1","product":"planned","replacement":"actual"},{"id":"2","product":"planned","replacement":null},{"id":"3","product":null,"replacement":null}],"lines":[
 {"id":"1","name":" Oats ","decision":"store","quantity":"1.5","unit":"kg","product":"00000000-0000-4000-8000-00000000000A","place":"`+place+`","best_before":true,"use_by":false},
 {"id":"2","name":"Milk","decision":"store","quantity":"1","unit":"l","product":"`+product+`","place":""},
 {"id":"3","name":"Paper","decision":"no_stock","quantity":"1","unit":"piece","product":null,"place":null},
 {"id":"4","name":"Unknown","decision":"no_stock","quantity":"1","unit":"piece"}]}`), &history); err != nil {
		t.Fatal(err)
	}
	type line struct {
		product, name string
		replaced      bool
		purchase      checkoutPurchase
	}
	got := []line{}
	history.each(7, func(product, name string, replaced bool, purchase checkoutPurchase) {
		got = append(got, line{product, name, replaced, purchase})
	})
	want := []line{
		{"actual", "oats", true, checkoutPurchase{checkout: 7, day: "2026-03-29", stock: product, place: place, quantity: "1.5", unit: "kg", best: true}},
		{"", "paper", false, checkoutPurchase{checkout: 7, day: "2026-03-29", quantity: "1", unit: "piece"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}
