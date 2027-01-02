package store

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"time"
	"unicode"

	"household/internal/auth"
	"household/internal/value"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	checkoutHistoryWindow = 64
	checkoutHistoryBudget = 16 << 20
	checkoutNameWindow    = 5
	checkoutGuideTime     = 3 * time.Second
	checkoutGuideGrace    = time.Second
)

var errCheckoutGuideTime = errors.New("checkout suggestions ran out of time")

// CheckoutSuggestion carries an earlier decision over to a purchased position.
// It only prefills the review: lot dates are named, never filled in, the last
// amount is offered, and a price is not part of it.
type CheckoutSuggestion struct {
	Source     string                 `json:"source"`   // plan, product or name
	Decision   string                 `json:"decision"` // store, no_stock, or empty when only the last amount is known
	LastOn     string                 `json:"last_on"`
	Quantity   string                 `json:"quantity"`
	Unit       string                 `json:"unit"`
	BestBefore bool                   `json:"best_before"`
	UseBy      bool                   `json:"use_by"`
	Product    *CheckoutPantryProduct `json:"product,omitempty"`
	Location   *CheckoutPantryPlace   `json:"location,omitempty"`
}

type CheckoutPantryProduct struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Unit    string `json:"unit_code"`
	Integer bool   `json:"integer_quantities"`
	Version int64  `json:"version"`
}

type CheckoutPantryPlace struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Version int64  `json:"version"`
}

// guideCheckout adds the order of the list page and, for members who may
// complete the purchase, suggestions to a preview. It runs after the fingerprint
// was taken and leaves the reviewed list and items as they are, so neither the
// check for changes nor the saved purchase ever contains a suggestion.
//
// Nothing here may hold up a checkout. The guide reads in a savepoint and within
// its own short time; whatever stops it only leaves the fields empty. PostgreSQL
// ends a statement that takes too long, and the connection stays usable. One that
// no longer answers is given up a moment later: the comparison is complete by now.
func guideCheckout(ctx context.Context, tx pgx.Tx, id auth.Identity, source Record) {
	guide := &checkoutGuide{until: time.Now().Add(checkoutGuideTime), id: id}
	limited, cancel := context.WithDeadline(ctx, guide.until.Add(checkoutGuideGrace))
	defer cancel()
	err := guide.run(limited, tx, source)
	if err == nil {
		return
	}
	// Only a member who may complete the purchase gets suggestions, and so only such a member misses them.
	if id.CanWrite() {
		source["suggestions_unavailable"] = true
	}
	if ctx.Err() != nil {
		return // the reader left
	}
	// The state names the cause. A database message could quote stored values.
	state := "other"
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		state = pgErr.Code
	} else if errors.Is(err, errCheckoutGuideTime) || errors.Is(err, context.DeadlineExceeded) {
		state = "time"
	}
	slog.Default().Warn("shopping checkout shown without suggestions", "state", state)
}

type checkoutGuide struct {
	id     auth.Identity
	until  time.Time
	tx     pgx.Tx
	pantry int64 // data generation, 0 while the module is off
}

func (g *checkoutGuide) run(ctx context.Context, tx pgx.Tx, source Record) error {
	savepoint, err := tx.Begin(ctx)
	if err != nil {
		return err
	}
	// Only reads happen here. Rolling back also drops the shorter time limit, and
	// it ends after a time of its own if the connection stops answering only then.
	defer rollback(savepoint)
	g.tx = savepoint
	list, _ := source["list"].(Record)
	order, err := g.order(ctx, String(list["id"]))
	if err != nil {
		return err
	}
	source["order"] = order
	if !g.id.CanWrite() {
		return nil
	}
	shopping, err := g.modules(ctx)
	if err != nil {
		return err
	}
	suggestions := map[string]CheckoutSuggestion{}
	items, _ := source["items"].([]Record)
	if wants := wantedCheckoutItems(items); len(wants) > 0 {
		if suggestions, err = g.suggest(ctx, wants, shopping); err != nil {
			return err
		}
	}
	// A page opened before the pantry was switched or replaced must not use
	// destinations of this generation.
	source["pantry_generation"] = g.pantry
	source["suggestions"] = suggestions
	return nil
}

// read runs one statement within what is left of the guide's time.
func (g *checkoutGuide) read(ctx context.Context, scan func(pgx.Rows) error, sql string, args ...any) error {
	left := time.Until(g.until).Milliseconds()
	if left < 1 {
		return errCheckoutGuideTime
	}
	if _, err := g.tx.Exec(ctx, "SELECT set_config('statement_timeout',$1,true)", strconv.FormatInt(left, 10)); err != nil {
		return err
	}
	rows, err := g.tx.Query(ctx, sql, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err = scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// order follows the list page (shoppingBoardQuery): aisle, group, own order, name.
func (g *checkoutGuide) order(ctx context.Context, listID string) ([]string, error) {
	order := []string{}
	err := g.read(ctx, func(rows pgx.Rows) error {
		var item string
		err := rows.Scan(&item)
		order = append(order, item)
		return err
	}, `SELECT i.id::text FROM shopping.items i JOIN shopping.lists l ON l.household_id=i.household_id AND l.id=i.list_id
 LEFT JOIN shopping.aisles a ON a.household_id=i.household_id AND a.store_id=l.store_id AND lower(a.name)=lower(i.group_name)
 WHERE i.household_id=$1 AND i.list_id=$2
 ORDER BY coalesce(a.sort_order,1000000001),lower(i.group_name),i.sort_order,lower(i.name),i.id LIMIT 501`, g.id.HouseholdID, listID)
	return order, err
}

func (g *checkoutGuide) modules(ctx context.Context) (shopping int64, err error) {
	err = g.read(ctx, func(rows pgx.Rows) error { return rows.Scan(&shopping, &g.pantry) },
		`SELECT coalesce(max(data_generation) FILTER(WHERE module_id='shopping'),0),coalesce(max(data_generation) FILTER(WHERE module_id='pantry'),0)
 FROM core.module_states WHERE household_id=$1 AND module_id IN('shopping','pantry') AND state='enabled'`, g.id.HouseholdID)
	return shopping, err
}

// checkoutWant is one purchased position with the earlier purchases that may
// speak for it, the newest checkout first.
type checkoutWant struct {
	item    string
	product string // the shopping product actually bought, a replacement first
	name    string // empty with a replacement: what was planned does not name what was bought
	planned string // the pantry product a meal plan's need asks for
	same    []checkoutPurchase
	named   []checkoutPurchase
	names   int // checkouts in named
}

type checkoutPurchase struct {
	checkout int
	day      string
	stock    string // pantry product, empty when it was bought without storing
	place    string
	quantity string
	unit     string
	best     bool
	use      bool
}

func (p checkoutPurchase) stockID() string { return p.stock }
func (p checkoutPurchase) placeID() string { return p.place }

func wantedCheckoutItems(items []Record) []*checkoutWant {
	wants := []*checkoutWant{}
	for _, item := range items {
		if item["checked_at"] == nil || item["availability"] == "unavailable" {
			continue
		}
		want := &checkoutWant{item: String(item["id"]), product: String(item["product_id"]), name: checkoutName(String(item["name"]))}
		if replacement := String(item["replacement_product_id"]); replacement != "" {
			want.product, want.name = replacement, ""
		}
		wants = append(wants, want)
	}
	return wants
}

// checkoutName is the key names are compared by, without regard to case. It is
// built here instead of in SQL, where the result would depend on the locale the
// database was created with. Lower case alone would keep "ς" and "σ" apart,
// which share the capital "Σ".
func checkoutName(name string) string {
	return strings.Map(func(char rune) rune {
		first := char
		for other := unicode.SimpleFold(char); other != char; other = unicode.SimpleFold(other) {
			first = min(first, other)
		}
		return unicode.ToLower(first)
	}, strings.TrimSpace(name))
}

// add takes a purchase from history. Purchases arrive newest first.
func (w *checkoutWant) add(product, name string, replaced bool, purchase checkoutPurchase) {
	if w.product != "" && product == w.product && (len(w.same) == 0 || w.same[0].checkout == purchase.checkout) {
		w.same = append(w.same, purchase)
	}
	// A replacement was bought under the planned name, and another product variant
	// is known to be something else. Neither says what this name stands for.
	if w.name == "" || name != w.name || replaced || w.product != "" && product != "" && product != w.product {
		return
	}
	if last := len(w.named) - 1; last < 0 || w.named[last].checkout != purchase.checkout {
		if w.names == checkoutNameWindow {
			return
		}
		w.names++
	}
	w.named = append(w.named, purchase)
}

// follow picks the purchase to repeat. For a name, the purchases before it may
// only object: a name that stood for two pantry products says nothing.
func (w *checkoutWant) follow() (source string, purchases []checkoutPurchase) {
	if len(w.same) > 0 {
		source, purchases = "product", w.same
	} else if len(w.named) > 0 {
		source, purchases = "name", w.named
	}
	if _, single := oneOf(purchases, checkoutPurchase.stockID); !single {
		return "", nil
	}
	for n := range purchases {
		if purchases[n].checkout != purchases[0].checkout {
			return source, purchases[:n]
		}
	}
	return source, purchases
}

// oneOf returns the only value that is set, or reports that there are several.
func oneOf(purchases []checkoutPurchase, field func(checkoutPurchase) string) (string, bool) {
	found := ""
	for _, purchase := range purchases {
		if next := field(purchase); next != "" && next != found {
			if found != "" {
				return "", false
			}
			found = next
		}
	}
	return found, true
}

type checkoutProposal struct {
	item, source, product, place string
	ask                          bool // the last purchase used several places
	purchases                    []checkoutPurchase
}

func (g *checkoutGuide) suggest(ctx context.Context, wants []*checkoutWant, shopping int64) (map[string]CheckoutSuggestion, error) {
	stored := map[string][]checkoutPurchase{}
	if g.pantry > 0 {
		if err := g.planned(ctx, wants, shopping, stored); err != nil {
			return nil, err
		}
	}
	if err := g.history(ctx, wants, stored); err != nil {
		return nil, err
	}
	proposals := make([]checkoutProposal, 0, len(wants))
	for _, want := range wants {
		p := checkoutProposal{item: want.item, source: "plan", product: want.planned, purchases: stored[want.planned]}
		if want.planned == "" {
			p.source, p.purchases = want.follow()
			p.product, _ = oneOf(p.purchases, checkoutPurchase.stockID)
		}
		if p.source == "" {
			continue
		}
		var single bool
		p.place, single = oneOf(p.purchases, checkoutPurchase.placeID)
		p.ask = !single
		proposals = append(proposals, p)
	}
	return g.complete(ctx, proposals)
}

// planned finds the pantry product behind positions a meal plan created. A need
// that waits for a review or belongs to replaced module data does not count, and
// with a replacement something else was bought than the plan asked for. Neither
// does a position count whose name or variant somebody changed since the planner
// last wrote or accepted it: its receipt says what the position stood for then.
// A receipt holds up to 500 positions, so both parts are materialized. Without
// that PostgreSQL may take the same receipt apart again for every need.
func (g *checkoutGuide) planned(ctx context.Context, wants []*checkoutWant, shopping int64, stored map[string][]checkoutPurchase) error {
	byItem := make(map[string]*checkoutWant, len(wants))
	items := make([]string, 0, len(wants))
	for _, want := range wants {
		if want.name != "" {
			byItem[want.item] = want
			items = append(items, want.item)
		}
	}
	return g.read(ctx, func(rows pgx.Rows) error {
		var item, product, name, variant string
		if err := rows.Scan(&item, &product, &name, &variant); err != nil {
			return err
		}
		if want := byItem[item]; want != nil && want.name == checkoutName(name) && want.product == variant {
			want.planned = product
			stored[product] = nil
		}
		return nil
	}, `WITH needs AS MATERIALIZED (
 SELECT r.id::text need,r.item_id::text item,r.product_id::text product,r.last_sync_operation_id operation
 FROM core.planning_purchase_requirements r
 JOIN pantry.products p ON p.household_id=r.household_id AND p.id=r.product_id AND p.archived_at IS NULL
 WHERE r.household_id=$1 AND r.item_id=ANY($2::uuid[]) AND r.active AND r.review_reason=''
 AND r.shopping_generation=$3 AND r.pantry_generation=$4),
 written AS MATERIALIZED (
 SELECT w.operation_id operation,s->>'requirement_id' need,
 coalesce(s#>>'{item_after,name}','') name,coalesce(s#>>'{item_after,product_id}','') variant
 FROM shopping.planning_purchase_receipts w CROSS JOIN LATERAL jsonb_array_elements(w.snapshot->'sources') s
 WHERE w.household_id=$1 AND w.operation_id IN(SELECT operation FROM needs))
 SELECT n.item,n.product,w.name,w.variant FROM needs n JOIN written w USING(operation,need)`, g.id.HouseholdID, items, shopping, g.pantry)
}

type checkoutHistory struct {
	Day   string `json:"day"`
	Items []struct {
		ID          string `json:"id"`
		Product     string `json:"product"`
		Replacement string `json:"replacement"`
	} `json:"items"`
	Lines []struct {
		ID         string `json:"id"`
		Name       string `json:"name"`
		Decision   string `json:"decision"`
		Quantity   string `json:"quantity"`
		Unit       string `json:"unit"`
		Product    string `json:"product"`
		Place      string `json:"place"`
		BestBefore bool   `json:"best_before"`
		UseBy      bool   `json:"use_by"`
	} `json:"lines"`
}

// Only what a suggestion needs leaves the saved purchase. Prices, notes, the
// receipt and the names pantry records had at the time stay where they are.
const checkoutHistoryQuery = `SELECT CASE WHEN jsonb_typeof(c.snapshot->'source'->'items')='array' AND jsonb_typeof(c.snapshot->'lines')='array' THEN
 jsonb_build_object('day',left(c.snapshot->>'received_on',11),
 'items',(SELECT jsonb_agg(jsonb_build_object('id',left(i->>'id',37),'product',left(i->>'product_id',37),'replacement',left(i->>'replacement_product_id',37)))
 FROM jsonb_array_elements(c.snapshot->'source'->'items') i),
 'lines',(SELECT jsonb_agg(jsonb_build_object('id',left(l->>'item_id',37),'name',left(l->>'name',201),'decision',l->>'decision',
 'quantity',left(l->>'quantity',32),'unit',left(l->>'unit',16),'product',left(l#>>'{stock,product_id}',37),'place',left(l#>>'{stock,location_id}',37),
 'best_before',coalesce(l#>>'{stock,best_before}','')<>'','use_by',coalesce(l#>>'{stock,use_by}','')<>''))
 FROM jsonb_array_elements(c.snapshot->'lines') l WHERE l->>'decision' IN('store','no_stock'))) END
 FROM shopping.checkouts c WHERE c.household_id=$1 AND c.id=ANY($2::uuid[]) ORDER BY c.created_at DESC,c.id DESC`

// history reads the newest completed checkouts that fit the window and the byte
// budget. Unlike repurchase planning, which needs the whole window, a suggestion
// stands on the purchases it was taken from, so older ones may simply be missing.
func (g *checkoutGuide) history(ctx context.Context, wants []*checkoutWant, stored map[string][]checkoutPurchase) error {
	checkouts, total := make([]string, 0, checkoutHistoryWindow), int64(0)
	full := false
	err := g.read(ctx, func(rows pgx.Rows) error {
		var checkout string
		var size int64
		if err := rows.Scan(&checkout, &size); err != nil {
			return err
		}
		total += size
		if full = full || total > checkoutHistoryBudget; !full {
			checkouts = append(checkouts, checkout)
		}
		return nil
	}, "SELECT id::text,history_bytes FROM shopping.checkouts WHERE household_id=$1 ORDER BY created_at DESC,id DESC LIMIT $2", g.id.HouseholdID, checkoutHistoryWindow)
	if err != nil || len(checkouts) == 0 {
		return err
	}
	byProduct, byName := map[string][]*checkoutWant{}, map[string][]*checkoutWant{}
	for _, want := range wants {
		if want.product != "" {
			byProduct[want.product] = append(byProduct[want.product], want)
		}
		if want.name != "" {
			byName[want.name] = append(byName[want.name], want)
		}
	}
	number := 0
	return g.read(ctx, func(rows pgx.Rows) error {
		if time.Now().After(g.until) {
			return errCheckoutGuideTime
		}
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		number++
		var history checkoutHistory
		if raw == nil || json.Unmarshal(raw, &history) != nil {
			return nil // an unreadable purchase is no evidence
		}
		history.each(number, func(product, name string, replaced bool, purchase checkoutPurchase) {
			if lines, asked := stored[purchase.stock]; asked && purchase.stock != "" && (len(lines) == 0 || lines[0].checkout == number) {
				stored[purchase.stock] = append(lines, purchase)
			}
			for _, want := range byName[name] {
				want.add(product, name, replaced, purchase)
			}
			for _, want := range byProduct[product] {
				if want.name != name { // else the line above has added it
					want.add(product, name, replaced, purchase)
				}
			}
		})
		return nil
	}, checkoutHistoryQuery, g.id.HouseholdID, checkouts)
}

func (h checkoutHistory) each(number int, use func(product, name string, replaced bool, purchase checkoutPurchase)) {
	items := make(map[string]int, len(h.Items))
	for n, item := range h.Items {
		items[item.ID] = n
	}
	for _, line := range h.Lines {
		n, known := items[line.ID]
		stock, place := strings.ToLower(line.Product), strings.ToLower(line.Place)
		if !known || line.Decision == "store" && (!value.ValidUUID(stock) || !value.ValidUUID(place)) {
			continue
		}
		product, replaced := h.Items[n].Product, h.Items[n].Replacement != ""
		if replaced {
			product = h.Items[n].Replacement
		}
		use(product, checkoutName(line.Name), replaced, checkoutPurchase{checkout: number, day: h.Day, stock: stock, place: place,
			quantity: line.Quantity, unit: line.Unit, best: line.BestBefore, use: line.UseBy})
	}
}

// complete keeps the destinations that still exist and can be chosen, with the
// names and versions they have now.
func (g *checkoutGuide) complete(ctx context.Context, proposals []checkoutProposal) (map[string]CheckoutSuggestion, error) {
	products, places := map[string]*CheckoutPantryProduct{}, map[string]*CheckoutPantryPlace{}
	newest := map[string]*CheckoutPantryPlace{}
	if g.pantry > 0 {
		if err := g.destinations(ctx, proposals, products, places); err != nil {
			return nil, err
		}
		open := []string{}
		for _, p := range proposals {
			if products[p.product] != nil && places[p.place] == nil && !p.ask {
				open = append(open, p.product)
			}
		}
		if err := g.newestPlaces(ctx, open, newest); err != nil {
			return nil, err
		}
	}
	suggestions := make(map[string]CheckoutSuggestion, len(proposals))
	for _, p := range proposals {
		out := CheckoutSuggestion{Source: p.source}
		if len(p.purchases) > 0 {
			out.LastOn = p.purchases[0].day
		}
		// Several lines of one purchase have no single last amount.
		if len(p.purchases) == 1 {
			out.Quantity, out.Unit = p.purchases[0].quantity, p.purchases[0].unit
		}
		switch {
		case p.product == "":
			out.Decision = "no_stock"
		case products[p.product] != nil:
			out.Decision, out.Product, out.Location = "store", products[p.product], places[p.place]
			if out.Location == nil && !p.ask {
				out.Location = newest[p.product]
			}
			for _, purchase := range p.purchases {
				out.BestBefore, out.UseBy = out.BestBefore || purchase.best, out.UseBy || purchase.use
			}
		case out.Quantity == "":
			continue
		}
		suggestions[p.item] = out
	}
	return suggestions, nil
}

func (g *checkoutGuide) destinations(ctx context.Context, proposals []checkoutProposal, products map[string]*CheckoutPantryProduct, places map[string]*CheckoutPantryPlace) error {
	productIDs, placeIDs := []string{}, []string{}
	for _, p := range proposals {
		if p.product != "" {
			productIDs = append(productIDs, p.product)
		}
		if p.place != "" {
			placeIDs = append(placeIDs, p.place)
		}
	}
	err := g.read(ctx, func(rows pgx.Rows) error {
		var p CheckoutPantryProduct
		if err := rows.Scan(&p.ID, &p.Name, &p.Unit, &p.Integer, &p.Version); err != nil {
			return err
		}
		products[p.ID] = &p
		return nil
	}, "SELECT id::text,name,unit_code,integer_quantities,version FROM pantry.products WHERE household_id=$1 AND id=ANY($2::uuid[]) AND archived_at IS NULL", g.id.HouseholdID, productIDs)
	if err != nil {
		return err
	}
	return g.read(ctx, func(rows pgx.Rows) error {
		var p CheckoutPantryPlace
		if err := rows.Scan(&p.ID, &p.Name, &p.Version); err != nil {
			return err
		}
		places[p.ID] = &p
		return nil
	}, "SELECT id::text,name,version FROM pantry.locations WHERE household_id=$1 AND id=ANY($2::uuid[]) AND archived_at IS NULL", g.id.HouseholdID, placeIDs)
}

// newestPlaces finds where the newest batch of each product was put, among the
// places still in use.
func (g *checkoutGuide) newestPlaces(ctx context.Context, products []string, places map[string]*CheckoutPantryPlace) error {
	if len(products) == 0 {
		return nil
	}
	return g.read(ctx, func(rows pgx.Rows) error {
		var product string
		var place CheckoutPantryPlace
		if err := rows.Scan(&product, &place.ID, &place.Name, &place.Version); err != nil {
			return err
		}
		places[product] = &place
		return nil
	}, `SELECT p.id::text,newest.id::text,newest.name,newest.version FROM (SELECT DISTINCT unnest($2::uuid[]) id) p
 CROSS JOIN LATERAL (SELECT l.id,l.name,l.version FROM pantry.lots t
 JOIN pantry.locations l ON l.household_id=t.household_id AND l.id=t.location_id AND l.archived_at IS NULL
 WHERE t.household_id=$1 AND t.product_id=p.id ORDER BY t.created_at DESC,t.id DESC LIMIT 1) newest`, g.id.HouseholdID, products)
}
