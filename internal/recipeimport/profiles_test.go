package recipeimport

import (
	"slices"
	"strings"
	"testing"

	"household/internal/i18n"
)

// tandoorExport mirrors a recipe.json written by Tandoor's RecipeExportSerializer:
// ingredients are nested in steps, amounts come from CustomDecimalField through
// DRF's JSONRenderer (float numbers), headings are is_header rows with the text
// in note, and the step and row arrays are not necessarily in "order" sequence.
const tandoorExport = `{
 "name": "Salat",
 "description": "Sommersalat",
 "keywords": [{"name": "vegan", "description": "", "created_at": "2025-05-01T10:00:00+02:00", "updated_at": "2025-05-01T10:00:00+02:00"}],
 "steps": [
  {"name": "Dressing", "instruction": "Alles verrühren.", "ingredients": [
   {"food": null, "unit": null, "amount": 0.0, "note": "Für das Dressing", "order": 0, "is_header": true, "no_amount": true},
   {"food": {"name": "Olivenöl", "plural_name": null, "ignore_shopping": false, "supermarket_category": null},
    "unit": {"name": "EL", "plural_name": null, "description": null}, "amount": 3.0, "note": "", "order": 2, "is_header": false, "no_amount": false},
   {"food": {"name": "Salz", "plural_name": null, "ignore_shopping": true, "supermarket_category": null},
    "unit": null, "amount": 0.0, "note": "", "order": 1, "is_header": false, "no_amount": true}
  ], "time": 5, "order": 1, "show_as_header": false, "show_ingredients_table": true},
  {"name": "", "instruction": "Tomaten schneiden.", "ingredients": [
   {"food": {"name": "Tomate", "plural_name": "Tomaten", "ignore_shopping": false, "supermarket_category": {"name": "Gemüse", "description": null}},
    "unit": {"name": "Stück", "plural_name": null, "description": null}, "amount": 2.0, "note": "", "order": 0, "is_header": false, "no_amount": false},
   {"food": {"name": "Basilikum", "plural_name": null, "ignore_shopping": false, "supermarket_category": null},
    "unit": {"name": "Bund", "plural_name": "Bunde", "description": null}, "amount": 1.0, "note": "frisch", "order": 1, "is_header": false, "no_amount": false}
  ], "time": 0, "order": 0, "show_as_header": false, "show_ingredients_table": true}
 ],
 "working_time": 10, "waiting_time": 0, "internal": true, "nutrition": null, "servings": 2, "servings_text": "", "source_url": null
}`

// tandoorDecimalStrings uses the older DecimalField rendering ("2.000").
const tandoorDecimalStrings = `{"name":"Salat","servings":2,"keywords":[{"name":"vegan"}],"steps":[{"name":"","instruction":"Schneiden","ingredients":[
 {"food":{"name":"Tomate"},"unit":{"name":"Stück"},"amount":"2.000","note":"","order":0,"is_header":false,"no_amount":false},
 {"food":{"name":"Basilikum"},"unit":{"name":"Bund"},"amount":"1.000","note":"frisch","order":1,"is_header":false,"no_amount":false}],
 "time":0,"order":0,"show_as_header":false}],"working_time":10,"waiting_time":0,"internal":true,"source_url":null}`

// mealieExport mirrors a current Mealie recipe document (camelCase aliases):
// parsed rows carry food and unit objects plus a display line, an unparsed row
// keeps the whole line in note with a default quantity, and recipeServings is
// 0 when no servings were entered.
const mealieExport = `{
 "id": "0d0c3c1e-5a52-4a40-9c39-9b1f0f3a7a11", "userId": "7d1e", "groupId": "2b1a", "householdId": "9c4f",
 "name": "Kartoffelsuppe", "slug": "kartoffelsuppe", "image": "Zx7a",
 "recipeServings": 0.0, "recipeYieldQuantity": 0.0, "recipeYield": null,
 "totalTime": null, "prepTime": "15 minutes", "cookTime": null, "performTime": "PT45M",
 "description": "Einfach und warm", "recipeCategory": [],
 "tags": [{"id": "t1", "groupId": "2b1a", "name": "Suppe", "slug": "suppe"}, {"id": "t2", "groupId": "2b1a", "name": " ", "slug": "leer"}],
 "tools": [], "rating": null, "orgURL": "https://example.com/suppe", "dateAdded": "2025-01-01",
 "recipeIngredient": [
  {"quantity": 200.0, "unit": {"id": "u1", "name": "gram", "pluralName": "grams", "description": "", "fraction": true, "abbreviation": "g", "pluralAbbreviation": "", "useAbbreviation": false},
   "food": {"id": "f1", "name": "Kartoffeln", "pluralName": null}, "note": "geschält", "display": "200 g Kartoffeln geschält", "title": "Suppe", "originalText": null, "referenceId": "r1"},
  {"quantity": 2.0, "unit": {"id": "u2", "name": "Bund", "abbreviation": ""}, "food": {"id": "f2", "name": "Petersilie"}, "note": "gehackt",
   "display": "2 Bund Petersilie gehackt", "title": null, "originalText": null, "referenceId": "r2"},
  {"quantity": 2.0, "unit": {"id": "u3", "name": "Zehe"}, "food": {"id": "f3", "name": "Knoblauch"}, "note": "", "referenceId": "r3"},
  {"quantity": 0.3333333333333333, "unit": {"id": "u4", "name": "teaspoon", "abbreviation": "tsp"}, "food": {"id": "f4", "name": "Muskat"},
   "note": "", "display": "⅓ teaspoon Muskat", "referenceId": "r4"},
  {"quantity": 1.0, "unit": null, "food": null, "note": "1 Prise Salz und Pfeffer", "display": "1 Prise Salz und Pfeffer",
   "originalText": "1 Prise Salz und Pfeffer", "referenceId": "r5"}
 ],
 "recipeInstructions": [{"id": "i1", "title": "", "summary": "", "text": "Kochen", "ingredientReferences": []}],
 "settings": {"public": true, "showNutrition": false, "showAssets": false, "landscapeView": false, "disableComments": false, "locked": false},
 "nutrition": {}, "assets": [], "notes": [], "extras": {}, "comments": []
}`

// mealieV1Export uses Mealie 1.x fields: isFood/disableAmount on rows, a
// default quantity of 1 on unparsed rows and the legacy cookTime.
const mealieV1Export = `{"name":"Brot","recipeYield":"1 Laib","prepTime":"PT20M","cookTime":"1 Hour","recipeIngredient":[
 {"title":null,"note":"500 g Mehl","unit":null,"food":null,"disableAmount":true,"quantity":1.0,"originalText":"500 g Mehl","referenceId":"r1","isFood":false,"display":"500 g Mehl"},
 {"title":"","note":"","unit":{"name":"gram","abbreviation":"g"},"food":{"name":"Salz"},"disableAmount":false,"quantity":10.0,"isFood":true,"display":"10 gram Salz"}],
 "recipeInstructions":[{"text":"Backen"}],"tags":[],"settings":{"disableAmount":false}}`

// requireLosses checks that want is reported and that every reported loss is
// catalogued, because the review page translates losses by exact lookup.
func requireLosses(t *testing.T, got []string, want []string, absent []string) {
	t.Helper()
	for _, loss := range want {
		if !slices.Contains(got, loss) {
			t.Errorf("loss %q missing from %q", loss, got)
		}
	}
	for _, loss := range absent {
		if slices.Contains(got, loss) {
			t.Errorf("unexpected loss %q in %q", loss, got)
		}
	}
	for _, loss := range got {
		if _, ok := i18n.Lookup("en", loss); !ok {
			t.Errorf("loss %q has no English catalog entry", loss)
		}
	}
}

func requireIngredients(t *testing.T, got, want []Ingredient) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("ingredients differ\n got: %+v\nwant: %+v", got, want)
	}
}

func TestParseTandoorJSONStepIngredients(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		raw   string
		want  []Ingredient
		steps []string
		exact bool
	}{
		{name: "current export with headings and order", raw: tandoorExport, want: []Ingredient{
			{Name: "Tomate", Quantity: "2", Unit: "piece"},
			{Name: "Basilikum", QuantityNote: "1 Bund (Einheit aus Quelle prüfen); frisch"},
			{Name: "Salz", Section: "Für das Dressing"},
			{Name: "Olivenöl", Section: "Für das Dressing", Quantity: "3", Unit: "tbsp"},
		}, steps: []string{"Tomaten schneiden.", "Alles verrühren."}},
		{name: "older decimal strings", raw: tandoorDecimalStrings, want: []Ingredient{
			{Name: "Tomate", Quantity: "2", Unit: "piece"},
			{Name: "Basilikum", QuantityNote: "1 Bund (Einheit aus Quelle prüfen); frisch"},
		}, steps: []string{"Schneiden"}},
		{name: "documented contract fixture", raw: `{"name":"Suppe","servings":2,"keywords":[{"name":"vegan"}],"steps":[{"instruction":"Kochen","ingredients":[{"food":{"name":"Wasser"},"unit":{"name":"l"},"amount":1.0,"note":"","order":0,"is_header":false,"no_amount":false}],"order":0}],"working_time":10,"waiting_time":0}`,
			want: []Ingredient{{Name: "Wasser", Quantity: "1", Unit: "l"}}, steps: []string{"Kochen"}, exact: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			items, err := ParseTandoorJSON([]byte(tt.raw))
			if err != nil || len(items) != 1 {
				t.Fatalf("parse: %+v, %v", items, err)
			}
			item := items[0]
			requireIngredients(t, item.Ingredients, tt.want)
			var steps []string
			for _, step := range item.Steps {
				steps = append(steps, step.Instruction)
			}
			if !slices.Equal(steps, tt.steps) || !slices.Equal(item.Tags, []string{"vegan"}) ||
				item.PrepMinutes != 10 || item.Servings != "2" || item.SourceURL != "" {
				t.Fatalf("recipe fields: %+v", item)
			}
			want, absent := []string{lossInexactQuantities}, []string{lossFreeTextQuantities, lossUnnamedIngredients, lossPrepMinutes, lossCookMinutes}
			if tt.exact {
				want, absent = nil, append(absent, lossInexactQuantities)
			}
			requireLosses(t, item.Losses, want, absent)
		})
	}
}

func TestParseMealieIngredientRows(t *testing.T) {
	t.Parallel()
	t.Run("current export", func(t *testing.T) {
		t.Parallel()
		items, err := ParseMealie([]byte(mealieExport))
		if err != nil || len(items) != 1 {
			t.Fatalf("parse: %+v, %v", items, err)
		}
		item := items[0]
		requireIngredients(t, item.Ingredients, []Ingredient{
			{Section: "Suppe", Name: "Kartoffeln", Quantity: "200", Unit: "g", QuantityNote: "geschält"},
			{Section: "Suppe", Name: "Petersilie", QuantityNote: "2 Bund (Einheit aus Quelle prüfen); gehackt"},
			{Section: "Suppe", Name: "Knoblauch", QuantityNote: "2 Zehe (Einheit aus Quelle prüfen)"},
			{Section: "Suppe", Name: "Muskat", QuantityNote: "0.3333333333333333 teaspoon (Menge aus Quelle prüfen)"},
			{Section: "Suppe", Name: "1 Prise Salz und Pfeffer", QuantityNote: "Menge aus Freitext prüfen"},
		})
		if item.Servings != "1" || item.PrepMinutes != 0 || item.CookMinutes != 45 ||
			!slices.Equal(item.Tags, []string{"Suppe"}) || item.SourceURL != "https://example.com/suppe" {
			t.Fatalf("recipe fields: %+v", item)
		}
		requireLosses(t, item.Losses,
			[]string{lossInexactQuantities, lossFreeTextQuantities, lossPrepMinutes, lossBlankTags},
			[]string{lossCookMinutes, lossUnnamedIngredients})
	})
	t.Run("version 1 row flags", func(t *testing.T) {
		t.Parallel()
		items, err := ParseMealie([]byte(mealieV1Export))
		if err != nil || len(items) != 1 {
			t.Fatalf("parse: %+v, %v", items, err)
		}
		requireIngredients(t, items[0].Ingredients, []Ingredient{
			{Name: "500 g Mehl", QuantityNote: "Menge aus Freitext prüfen"},
			{Name: "Salz", Quantity: "10", Unit: "g"},
		})
		if items[0].PrepMinutes != 20 || items[0].CookMinutes != 0 || items[0].Servings != "1" {
			t.Fatalf("recipe fields: %+v", items[0])
		}
		requireLosses(t, items[0].Losses, []string{lossFreeTextQuantities, lossCookMinutes},
			[]string{lossPrepMinutes, lossInexactQuantities})
	})
	t.Run("version 1 row keeps a quantity other than the default", func(t *testing.T) {
		t.Parallel()
		// Mealie shows an unparsed row's quantity before its note unless it is
		// the default 1: quantity 2 with the note "Dosen Tomaten" displays as
		// "2 Dosen Tomaten". A row without a note keeps its original line,
		// which already carries the quantity.
		raw := `{"name":"Sugo","recipeIngredient":[
 {"title":"","note":"Dosen Tomaten","unit":null,"food":null,"disableAmount":true,"quantity":2.0,"isFood":false,"display":"2 Dosen Tomaten"},
 {"title":"","note":"Basilikum","unit":null,"food":null,"disableAmount":true,"quantity":1.0,"isFood":false,"display":"Basilikum"},
 {"title":"","note":"Prise Zucker","unit":null,"food":null,"quantity":0.5},
 {"title":"","note":"","unit":null,"food":null,"quantity":3.0,"isFood":false,"originalText":"3 Knoblauchzehen"}],
 "recipeInstructions":[{"text":"Köcheln"}],"settings":{"disableAmount":false}}`
		items, err := ParseMealie([]byte(raw))
		if err != nil || len(items) != 1 {
			t.Fatalf("parse: %+v, %v", items, err)
		}
		requireIngredients(t, items[0].Ingredients, []Ingredient{
			{Name: "2 Dosen Tomaten", QuantityNote: "Menge aus Freitext prüfen"},
			{Name: "Basilikum", QuantityNote: "Menge aus Freitext prüfen"},
			{Name: "0.5 Prise Zucker", QuantityNote: "Menge aus Freitext prüfen"},
			{Name: "3 Knoblauchzehen", QuantityNote: "Menge aus Freitext prüfen"},
		})
	})
	t.Run("recipe hides amounts", func(t *testing.T) {
		t.Parallel()
		// Under the recipe setting Mealie shows only each row's note, so a
		// quantity other than 1 stays hidden as well.
		raw := `{"name":"Tee","recipeIngredient":[{"quantity":1.0,"unit":{"name":"piece"},"food":{"name":"Tee"},"note":"1 Beutel Schwarztee","display":"1 piece Tee 1 Beutel Schwarztee"},
 {"quantity":2.0,"unit":null,"food":null,"note":"Zitronenscheiben"}],"recipeInstructions":[{"text":"Ziehen lassen"}],"settings":{"disableAmount":true}}`
		items, err := ParseMealie([]byte(raw))
		if err != nil || len(items) != 1 {
			t.Fatalf("parse: %+v, %v", items, err)
		}
		requireIngredients(t, items[0].Ingredients, []Ingredient{
			{Name: "1 Beutel Schwarztee", QuantityNote: "Menge aus Freitext prüfen"},
			{Name: "Zitronenscheiben", QuantityNote: "Menge aus Freitext prüfen"},
		})
	})
	t.Run("documented contract fixture", func(t *testing.T) {
		t.Parallel()
		raw := `{"name":"Suppe","recipeServings":2,"recipeIngredient":[{"quantity":1,"unit":{"name":"liter","abbreviation":"l"},"food":{"name":"Wasser"},"note":"","display":"1 l Wasser"}],"recipeInstructions":[{"text":"Kochen"}]}`
		items, err := ParseMealie([]byte(raw))
		if err != nil || len(items) != 1 || items[0].Servings != "2" {
			t.Fatalf("parse: %+v, %v", items, err)
		}
		requireIngredients(t, items[0].Ingredients, []Ingredient{{Name: "Wasser", Quantity: "1", Unit: "l"}})
	})
	t.Run("documented display shape", func(t *testing.T) {
		t.Parallel()
		raw := `{"name":"Suppe","recipeServings":2,"recipeIngredient":[{"display":"Wasser","quantity":1,"unit":{"name":"l"}}],"recipeInstructions":[{"text":"Kochen"}]}`
		items, err := ParseMealie([]byte(raw))
		if err != nil || len(items) != 1 || items[0].Servings != "2" {
			t.Fatalf("parse: %+v, %v", items, err)
		}
		requireIngredients(t, items[0].Ingredients, []Ingredient{{Name: "Wasser", Quantity: "1", Unit: "l"}})
	})
	t.Run("parsed row without note keeps the original line", func(t *testing.T) {
		t.Parallel()
		// Mealie's parser moved "fine sea" out of food and unit; only
		// originalText still has it. The quantity note keeps its 300-rune bound.
		long := strings.Repeat("ä", 350)
		raw := `{"name":"Salzkruste","recipeServings":2,"recipeIngredient":[
 {"quantity":1,"unit":{"name":"gram","abbreviation":"g"},"food":{"name":"Salt"},"note":"","originalText":"1 g fine sea salt","display":"1 g Salt"},
 {"quantity":2,"unit":{"name":"gram","abbreviation":"g"},"food":{"name":"Pfeffer"},"note":"","originalText":"` + long + `"},
 {"quantity":3,"unit":{"name":"gram","abbreviation":"g"},"food":{"name":"Zucker"},"note":"fein","originalText":"3 g Zucker fein gemahlen"}],
 "recipeInstructions":[{"text":"Würzen"}]}`
		items, err := ParseMealie([]byte(raw))
		if err != nil || len(items) != 1 {
			t.Fatalf("parse: %+v, %v", items, err)
		}
		requireIngredients(t, items[0].Ingredients, []Ingredient{
			{Name: "Salt", Quantity: "1", Unit: "g", QuantityNote: "1 g fine sea salt"},
			{Name: "Pfeffer", Quantity: "2", Unit: "g", QuantityNote: strings.Repeat("ä", 300)},
			{Name: "Zucker", Quantity: "3", Unit: "g", QuantityNote: "fein"},
		})
		requireLosses(t, items[0].Losses, []string{lossShortenedText}, []string{lossInexactQuantities, lossFreeTextQuantities})
	})
}

// Hand-made files keep a top-level ingredients list; each row must become an
// ingredient Normalize accepts, or be left out with a loss note.
func TestIngredientQuantityAndUnitFallbacks(t *testing.T) {
	t.Parallel()
	longNote := strings.Repeat("ä", 350)
	raw := `{"name":"Probe","servings":1,"steps":[{"instruction":"Mischen"}],"ingredients":[
 {"name":"Mehl","amount":"2E+2","unit":"g"},
 {"name":"Zucker","amount":"1.0000001","unit":"g"},
 {"name":"Hefe","amount":-1,"unit":"g"},
 {"name":"Wasser","amount":2000000,"unit":"ml"},
 {"name":"Salz","amount":0,"unit":"Prise"},
 {"name":"Öl","amount":2,"unit":"tbsp","note":"kalt gepresst"},
 {"name":"Mehl","amount":"2","unit":{"name":"cup"},"note":"sifted"},
 {"name":"Pfeffer","amount":1,"unit":"Msp","note":"` + longNote + `"},
 {"food":null,"unit":null,"amount":1,"note":""},
 {"is_header":true,"note":""},
 "",
 {"name":"Kräuter","amount":"1,5","unit":"EL"}]}`
	items, err := ParseTandoorJSON([]byte(raw))
	if err != nil || len(items) != 1 {
		t.Fatalf("parse: %+v, %v", items, err)
	}
	pepper := string([]rune("1 Msp (Einheit aus Quelle prüfen); " + longNote)[:300])
	requireIngredients(t, items[0].Ingredients, []Ingredient{
		{Name: "Mehl", Quantity: "200", Unit: "g"},
		{Name: "Zucker", QuantityNote: "1.0000001 g (Menge aus Quelle prüfen)"},
		{Name: "Hefe", QuantityNote: "-1 g (Menge aus Quelle prüfen)"},
		{Name: "Wasser", QuantityNote: "2000000 ml (Menge aus Quelle prüfen)"},
		{Name: "Salz", QuantityNote: "Prise (Einheit aus Quelle prüfen)"},
		{Name: "Öl", Quantity: "2", Unit: "tbsp", QuantityNote: "kalt gepresst"},
		{Name: "Mehl", QuantityNote: "2 cup (Einheit aus Quelle prüfen); sifted"},
		{Name: "Pfeffer", QuantityNote: pepper},
		{Name: "Kräuter", Quantity: "1.5", Unit: "tbsp"},
	})
	requireLosses(t, items[0].Losses, []string{lossInexactQuantities, lossShortenedText, lossUnnamedIngredients},
		[]string{lossFreeTextQuantities})
}

func TestParseSchemaJSONLDBoundsFreeTextAndTags(t *testing.T) {
	t.Parallel()
	long := strings.TrimSpace(strings.Repeat("Mehl ", 50))
	raw := `{"@type":"Recipe","name":"Brot","recipeIngredient":["` + long + `","  ","2 Eier"],"recipeInstructions":["Backen"],"keywords":"vegan,quick,","prepTime":"P1DT2H","cookTime":"PT30M0S"}`
	items, err := ParseSchemaJSONLD([]byte(raw))
	if err != nil || len(items) != 1 {
		t.Fatalf("parse: %+v, %v", items, err)
	}
	item := items[0]
	requireIngredients(t, item.Ingredients, []Ingredient{
		{Name: strings.TrimSpace(long[:200]), QuantityNote: "Menge aus Freitext prüfen"},
		{Name: "2 Eier", QuantityNote: "Menge aus Freitext prüfen"},
	})
	if !slices.Equal(item.Tags, []string{"quick", "vegan"}) || item.PrepMinutes != 1560 || item.CookMinutes != 30 {
		t.Fatalf("recipe fields: %+v", item)
	}
	requireLosses(t, item.Losses, []string{lossFreeTextQuantities, lossShortenedText, lossBlankTags},
		[]string{lossPrepMinutes, lossCookMinutes})
}

func TestParsePaprikaJSONReportsTimes(t *testing.T) {
	t.Parallel()
	raw := `{"name":"Pie","servings":"4","ingredients":"1 kg Apfel\nZucker","directions":"Backen","prep_time":"10 min","cook_time":"45","categories":["Süß",""]}`
	items, err := ParsePaprikaJSON([]byte(raw))
	if err != nil || len(items) != 1 {
		t.Fatalf("parse: %+v, %v", items, err)
	}
	if items[0].PrepMinutes != 0 || items[0].CookMinutes != 45 || !slices.Equal(items[0].Tags, []string{"Süß"}) {
		t.Fatalf("recipe fields: %+v", items[0])
	}
	requireLosses(t, items[0].Losses, []string{lossPrepMinutes, lossFreeTextQuantities, lossBlankTags},
		[]string{lossCookMinutes})
}

func TestDurationMinutes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		raw     any
		minutes int
		ok      bool
	}{
		{name: "absent", raw: nil, ok: true},
		{name: "whole minutes", raw: "45", minutes: 45, ok: true},
		{name: "hours and minutes", raw: "PT1H30M", minutes: 90, ok: true},
		{name: "day and hours", raw: "P1DT2H", minutes: 1560, ok: true},
		{name: "zero seconds", raw: "PT30M0S", minutes: 30, ok: true},
		{name: "seconds round up", raw: "PT90S", minutes: 2, ok: true},
		{name: "a week", raw: "P7D", minutes: 10080, ok: true},
		{name: "over a week", raw: "P7DT1M", ok: false},
		{name: "hours over a week", raw: "PT169H", ok: false},
		{name: "negative minutes", raw: "-5", ok: false},
		{name: "free text", raw: "15 minutes", ok: false},
		{name: "empty period", raw: "P", ok: false},
		{name: "empty time part", raw: "PT", ok: false},
		{name: "weeks unsupported", raw: "P1W", ok: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			minutes, ok := durationMinutes(tt.raw)
			if minutes != tt.minutes || ok != tt.ok {
				t.Fatalf("durationMinutes(%v) = %d, %t; want %d, %t", tt.raw, minutes, ok, tt.minutes, tt.ok)
			}
		})
	}
}
