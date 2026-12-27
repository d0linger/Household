package recipeimport

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Loss notes reach the import review page, which translates them by exact
// catalog lookup. Keep each one constant and listed in internal/i18n.
const (
	lossPrepMinutes        = "Vorbereitungsdauer nicht exakt als Minuten übernommen"
	lossCookMinutes        = "Kochdauer nicht exakt als Minuten übernommen"
	lossFreeTextQuantities = "Freitext-Zutatenmengen vor dem Speichern prüfen"
	lossInexactQuantities  = "Nicht exakt übertragbare Zutatenmengen oder Einheiten stehen im Mengenhinweis; vor dem Speichern prüfen"
	lossUnnamedIngredients = "Zutatenzeilen ohne Namen wurden nicht übernommen"
	lossShortenedText      = "Zu lange Zutatenangaben wurden gekürzt; vor dem Speichern prüfen"
	lossBlankTags          = "Leere Tags wurden nicht übernommen"
)

// Quantity notes are stored with the draft as recipe data.
const (
	noteFreeText      = "Menge aus Freitext prüfen"
	noteCheckUnit     = "Einheit aus Quelle prüfen"
	noteCheckQuantity = "Menge aus Quelle prüfen"
)

var (
	// isoDuration accepts the day and time parts of an ISO 8601 duration.
	isoDuration = regexp.MustCompile(`^P(?:(\d{1,2})D)?(?:T(?:(\d{1,3})H)?(?:(\d{1,5})M)?(?:(\d{1,6})S)?)?$`)
	// sourceNumber accepts plain decimal amounts, including the exponent form
	// a JSON encoder may emit.
	sourceNumber = regexp.MustCompile(`^(?:\d{1,15}(?:[.,]\d{1,15})?|[.,]\d{1,15})(?:[eE][+-]?\d{1,2})?$`)
	millionRat   = big.NewRat(1_000_000, 1)
)

func decodeProfile(raw []byte) (any, error) {
	if len(raw) == 0 || len(raw) > MaxInputBytes || jsonDepth(raw) > 32 {
		return nil, errors.New("profil ist leer, zu groß oder zu tief verschachtelt")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var parsed any
	if err := decoder.Decode(&parsed); err != nil || decoder.Decode(new(any)) != io.EOF {
		return nil, errors.New("Profil-JSON ist ungültig")
	}
	return parsed, nil
}

func object(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func text(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case json.Number:
		return x.String()
	default:
		return ""
	}
}

func field(m map[string]any, names ...string) string {
	for _, name := range names {
		if value := text(m[name]); value != "" {
			return value
		}
	}
	return ""
}

func array(v any) []any {
	rows, _ := v.([]any)
	return rows
}

func truthy(v any) bool {
	b, ok := v.(bool)
	return ok && b
}

func firstText(values ...string) string {
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	return ""
}

// bounded trims and NFC-normalizes s the way Normalize does and cuts it to
// limit runes. The second result reports a cut.
func bounded(s string, limit int) (string, bool) {
	s = norm.NFC.String(strings.TrimSpace(s))
	if utf8.RuneCountInString(s) <= limit {
		return s, false
	}
	return strings.TrimSpace(string([]rune(s)[:limit])), true
}

func addLosses(item *Recipe, notes ...string) {
	item.Losses = appendLosses(item.Losses, notes...)
}

func appendLosses(losses []string, notes ...string) []string {
	for _, note := range notes {
		if !slices.Contains(losses, note) {
			losses = append(losses, note)
		}
	}
	return losses
}

// durationMinutes reads whole minutes or an ISO 8601 day/time duration and
// rounds seconds up. ok=false means the value is not taken over; it is never
// returned as an out-of-range number that would fail the whole recipe.
func durationMinutes(raw any) (int, bool) {
	value := strings.TrimSpace(text(raw))
	if value == "" {
		return 0, true
	}
	total := -1
	if parts := isoDuration.FindStringSubmatch(value); parts != nil {
		if value != "P" && !strings.HasSuffix(value, "T") {
			total = durationPart(parts[1])*1440 + durationPart(parts[2])*60 + durationPart(parts[3]) +
				(durationPart(parts[4])+59)/60
		}
	} else if minutes, err := strconv.Atoi(value); err == nil {
		total = minutes
	}
	if total < 0 || total > 10080 {
		return 0, false
	}
	return total, true
}

// durationPart converts a bounded digit group; an absent group is zero.
func durationPart(digits string) int {
	n, _ := strconv.Atoi(digits)
	return n
}

func setTimes(item *Recipe, prep, cook any) {
	var ok bool
	if item.PrepMinutes, ok = durationMinutes(prep); !ok {
		addLosses(item, lossPrepMinutes)
	}
	if item.CookMinutes, ok = durationMinutes(cook); !ok {
		addLosses(item, lossCookMinutes)
	}
}

func servings(v any) string {
	if options := array(v); len(options) > 0 {
		return servings(options[0])
	}
	s := strings.TrimSpace(text(v))
	if s == "" {
		return "1"
	}
	for _, suffix := range []string{" servings", " serving", " Portionen", " Portion"} {
		s = strings.TrimSuffix(s, suffix)
	}
	return strings.TrimSpace(s)
}

// zeroNumber reports a JSON number equal to zero.
func zeroNumber(v any) bool {
	n, ok := v.(json.Number)
	if !ok || !sourceNumber.MatchString(n.String()) {
		return false
	}
	r, valid := new(big.Rat).SetString(n.String())
	return valid && r.Sign() == 0
}

func splitLines(raw string) []string {
	parts := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if clean := strings.TrimSpace(part); clean != "" {
			out = append(out, clean)
		}
	}
	return out
}

// ordered returns rows sorted by their integer "order" field when every row
// has one. Ties and rows without a usable order keep the source sequence.
func ordered(rows []any) []any {
	keys := make([]int64, len(rows))
	for i, row := range rows {
		n, ok := object(row)["order"].(json.Number)
		if !ok {
			return rows
		}
		key, err := n.Int64()
		if err != nil {
			return rows
		}
		keys[i] = key
	}
	index := make([]int, len(rows))
	for i := range index {
		index[i] = i
	}
	slices.SortStableFunc(index, func(a, b int) int { return cmp.Compare(keys[a], keys[b]) })
	out := make([]any, len(rows))
	for i, source := range index {
		out[i] = rows[source]
	}
	return out
}

// ingredientProfile carries a source's rules for rows that were never parsed
// into food, unit and amount.
type ingredientProfile struct {
	// mealie applies Mealie's display rules: a row without food and unit, or
	// one marked as not being a food, is free text in note. Mealie shows its
	// quantity before the note unless it is the default 1.
	mealie bool
	// amountsHidden is Mealie's recipe setting disableAmount, under which
	// Mealie shows only each row's note.
	amountsHidden bool
}

type quantityKind int

const (
	quantityAbsent quantityKind = iota
	quantityExact
	quantityInexact
)

// importQuantity maps a source amount onto the exact recipe quantity contract
// (positive, at most one million, at most six decimals). Zero or missing
// amounts mean "no amount". Anything else that would need rounding or is out
// of range is returned unchanged as source text, never rounded.
func importQuantity(raw string) (string, quantityKind) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", quantityAbsent
	}
	if !sourceNumber.MatchString(raw) {
		return raw, quantityInexact
	}
	r, ok := new(big.Rat).SetString(strings.Replace(raw, ",", ".", 1))
	switch {
	case !ok:
		return raw, quantityInexact
	case r.Sign() == 0:
		return "", quantityAbsent
	case r.Cmp(millionRat) > 0 || !new(big.Rat).Mul(r, millionRat).IsInt():
		return raw, quantityInexact
	}
	exact := strings.TrimRight(strings.TrimRight(r.FloatString(6), "0"), ".")
	return exact, quantityExact
}

func normalizeUnit(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "piece", "pieces", "stück", "stueck":
		return "piece"
	case "g", "gram", "grams", "gramm":
		return "g"
	case "kg", "kilogram", "kilogramm":
		return "kg"
	case "ml", "milliliter", "millilitre":
		return "ml"
	case "l", "liter", "litre":
		return "l"
	case "tsp", "teaspoon", "tl":
		return "tsp"
	case "tbsp", "tablespoon", "el":
		return "tbsp"
	default:
		return ""
	}
}

// ingredientUnit returns the unit as the source wrote it and its Household
// code, which is empty when the unit has no exact equivalent.
func ingredientUnit(m map[string]any) (string, string) {
	var candidates []string
	if nested := object(m["unit"]); nested != nil {
		for _, key := range []string{"name", "abbreviation", "pluralName", "plural_name", "pluralAbbreviation"} {
			candidates = append(candidates, text(nested[key]))
		}
	} else {
		candidates = append(candidates, text(m["unit"]))
	}
	candidates = append(candidates, text(m["unitCode"]))
	written := ""
	for _, candidate := range candidates {
		if candidate = strings.TrimSpace(candidate); candidate == "" {
			continue
		}
		if written == "" {
			written = candidate
		}
		if code := normalizeUnit(candidate); code != "" {
			return written, code
		}
	}
	return written, ""
}

// recipeIngredients maps a free-text block or a row array. The second result
// lists loss notes for everything that was not transferred exactly.
func recipeIngredients(raw any, profile ingredientProfile) ([]Ingredient, []string) {
	if str := text(raw); str != "" {
		lines := splitLines(str)
		rows := make([]any, 0, len(lines))
		for _, line := range lines {
			rows = append(rows, line)
		}
		return ingredientRows(rows, profile)
	}
	return ingredientRows(array(raw), profile)
}

// ingredientRows maps one ordered row list. A section heading applies to the
// following rows of the same list only.
func ingredientRows(rows []any, profile ingredientProfile) ([]Ingredient, []string) {
	out := make([]Ingredient, 0, len(rows))
	var losses []string
	section := ""
	for _, row := range rows {
		item, notes, ok := ingredientRow(row, profile, &section)
		losses = appendLosses(losses, notes...)
		if ok {
			out = append(out, item)
		}
	}
	return out, losses
}

// ingredientRow maps one source row into a value Normalize accepts. ok=false
// means the row produced no ingredient: blank rows and section headings are
// dropped silently, rows without any usable name with a loss note.
func ingredientRow(row any, profile ingredientProfile, section *string) (Ingredient, []string, bool) {
	switch v := row.(type) {
	case nil:
		return Ingredient{}, nil, false
	case string, json.Number:
		line := strings.TrimSpace(text(v))
		if line == "" {
			return Ingredient{}, nil, false
		}
		return freeTextIngredient(line, *section)
	case map[string]any:
		return structuredIngredient(v, profile, section)
	default:
		return Ingredient{}, []string{lossUnnamedIngredients}, false
	}
}

// freeTextIngredient keeps an unparsed source line as the ingredient name.
func freeTextIngredient(line, section string) (Ingredient, []string, bool) {
	name, cut := bounded(line, 200)
	notes := []string{lossFreeTextQuantities}
	if cut {
		notes = append(notes, lossShortenedText)
	}
	return Ingredient{Name: name, Section: section, QuantityNote: noteFreeText}, notes, true
}

func structuredIngredient(m map[string]any, profile ingredientProfile, section *string) (Ingredient, []string, bool) {
	var notes []string
	var cut bool
	if truthy(m["is_header"]) {
		// Tandoor keeps a section heading as its own row, with the text in note.
		*section, cut = bounded(firstText(field(m, "note"), field(object(m["food"]), "name"), field(m, "original_text")), 300)
		if cut {
			notes = append(notes, lossShortenedText)
		}
		return Ingredient{}, notes, false
	}
	if title := field(m, "title"); strings.TrimSpace(title) != "" {
		// Mealie starts a section with a title on its first row.
		if *section, cut = bounded(title, 300); cut {
			notes = append(notes, lossShortenedText)
		}
	}
	name := firstText(field(object(m["food"]), "name", "pluralName", "plural_name"))
	written, unit := ingredientUnit(m)
	note := firstText(field(m, "note"))
	// Without a note, Mealie's original line is the only place where words the
	// parser kept out of food and unit (such as "fine sea") survive.
	detail := firstText(note, field(m, "originalText"))
	line := firstText(detail, field(m, "original_text", "display"))
	isFood, known := m["isFood"].(bool)
	unparsed := profile.mealie && (profile.amountsHidden || truthy(m["disableAmount"]) || known && !isFood ||
		name == "" && written == "")
	if unparsed && line != "" {
		if note != "" && !profile.amountsHidden {
			// A quantity such as the 2 of "2 Dosen Tomaten" is shown only
			// here; an original line used instead of a note already has it.
			if quantity, kind := importQuantity(field(m, "quantity")); kind != quantityAbsent && quantity != "1" {
				line = quantity + " " + note
			}
		}
		item, more, ok := freeTextIngredient(line, *section)
		return item, append(notes, more...), ok
	}
	lineIsName := false
	if name == "" {
		name = firstText(field(m, "name"))
	}
	if name == "" {
		name, lineIsName = line, true
	}
	if name == "" {
		return Ingredient{}, append(notes, lossUnnamedIngredients), false
	}
	item := Ingredient{Section: *section}
	var parts []string
	if !truthy(m["no_amount"]) {
		quantity, kind := importQuantity(field(m, "value", "quantity", "amount"))
		switch {
		case kind == quantityExact && (written == "" || unit != ""):
			item.Quantity, item.Unit = quantity, unit
		case kind == quantityExact:
			parts = append(parts, quantity+" "+written+" ("+noteCheckUnit+")")
		case kind == quantityInexact:
			parts = append(parts, strings.TrimSpace(quantity+" "+written)+" ("+noteCheckQuantity+")")
		case written != "":
			parts = append(parts, written+" ("+noteCheckUnit+")")
		}
		if len(parts) > 0 {
			notes = append(notes, lossInexactQuantities)
		}
	}
	if detail != "" && !lineIsName {
		parts = append(parts, detail)
	}
	if item.Name, cut = bounded(name, 200); cut {
		notes = append(notes, lossShortenedText)
	}
	if item.QuantityNote, cut = bounded(strings.Join(parts, "; "), 300); cut {
		notes = append(notes, lossShortenedText)
	}
	return item, notes, true
}

func setIngredients(item *Recipe, raw any, profile ingredientProfile) {
	var notes []string
	item.Ingredients, notes = recipeIngredients(raw, profile)
	addLosses(item, notes...)
}

// tandoorStepIngredients collects the ingredients that Tandoor's export nests
// in each step, in step order and then row order.
func tandoorStepIngredients(steps []any) ([]Ingredient, []string) {
	var out []Ingredient
	var losses []string
	for _, step := range steps {
		items, notes := ingredientRows(ordered(array(object(step)["ingredients"])), ingredientProfile{})
		out = append(out, items...)
		losses = appendLosses(losses, notes...)
	}
	return out, losses
}

func recipeSteps(raw any) []Step {
	if str := text(raw); str != "" {
		parts := splitLines(str)
		out := make([]Step, 0, len(parts))
		for _, part := range parts {
			out = append(out, Step{Instruction: part})
		}
		return out
	}
	out := []Step{}
	for _, row := range array(raw) {
		if str := text(row); str != "" {
			out = append(out, Step{Instruction: str})
			continue
		}
		m := object(row)
		if list := array(m["itemListElement"]); len(list) > 0 {
			out = append(out, recipeSteps(list)...)
			continue
		}
		if instruction := field(m, "text", "instruction", "name"); instruction != "" {
			out = append(out, Step{Instruction: instruction})
		}
	}
	return out
}

// tags returns trimmed tag names. dropped reports blank names that were left
// out instead of failing the whole recipe.
func tags(raw any) (out []string, dropped bool) {
	var names []string
	if str := text(raw); str != "" {
		names = strings.Split(str, ",")
	} else {
		for _, entry := range array(raw) {
			switch v := entry.(type) {
			case string, json.Number:
				names = append(names, text(v))
			case map[string]any:
				names = append(names, text(v["name"]))
			}
		}
	}
	out = make([]string, 0, len(names))
	for _, name := range names {
		if name = strings.TrimSpace(name); name == "" {
			dropped = true
			continue
		}
		out = append(out, name)
	}
	return out, dropped
}

func setTags(item *Recipe, raw any) {
	var dropped bool
	if item.Tags, dropped = tags(raw); dropped {
		addLosses(item, lossBlankTags)
	}
}

func schemaTypeRecipe(v any) bool {
	if str := text(v); str != "" {
		return str == "Recipe" || strings.HasSuffix(str, "/Recipe")
	}
	for _, entry := range array(v) {
		if schemaTypeRecipe(entry) {
			return true
		}
	}
	return false
}

func collectSchemaRecipes(v any, depth int, out *[]map[string]any) {
	if depth > 32 || len(*out) > MaxRecipes {
		return
	}
	if rows := array(v); rows != nil {
		for _, row := range rows {
			collectSchemaRecipes(row, depth+1, out)
		}
		return
	}
	m := object(v)
	if len(m) == 0 {
		return
	}
	if schemaTypeRecipe(m["@type"]) {
		*out = append(*out, m)
	}
	if graph, ok := m["@graph"]; ok {
		collectSchemaRecipes(graph, depth+1, out)
	}
}

func schemaRecipe(m map[string]any) (Recipe, error) {
	item := Recipe{Title: field(m, "name", "headline"), Summary: field(m, "description"),
		Servings: servings(m["recipeYield"]), SourceURL: field(m, "url"),
		Steps: recipeSteps(m["recipeInstructions"]), SourceFormat: "schemaorg-recipe"}
	setIngredients(&item, m["recipeIngredient"], ingredientProfile{})
	setTimes(&item, m["prepTime"], m["cookTime"])
	setTags(&item, m["keywords"])
	return normalizeExternalRecipe(item)
}

func normalizeExternalRecipe(item Recipe) (Recipe, error) {
	if item.SourceURL != "" {
		if _, err := CanonicalURL(item.SourceURL); err != nil {
			item.Losses = append(item.Losses, "Nicht-HTTPS- oder ungültige Quelladresse wurde nicht übernommen")
			item.SourceURL = ""
		}
	}
	return Normalize(item)
}

func ParseSchemaJSONLD(raw []byte) ([]Recipe, error) {
	parsed, err := decodeProfile(raw)
	if err != nil {
		return nil, err
	}
	var candidates []map[string]any
	collectSchemaRecipes(parsed, 0, &candidates)
	if len(candidates) == 0 || len(candidates) > MaxRecipes {
		return nil, errors.New("keine unterstützte oder zu viele Schema.org-Rezepte")
	}
	out := make([]Recipe, 0, len(candidates))
	for i, candidate := range candidates {
		item, parseErr := schemaRecipe(candidate)
		if parseErr != nil {
			return nil, fmt.Errorf("Schema.org-Rezept %d: %w", i+1, parseErr)
		}
		out = append(out, item)
	}
	return out, nil
}

func ParseMealie(raw []byte) ([]Recipe, error) {
	parsed, err := decodeProfile(raw)
	if err != nil {
		return nil, err
	}
	m := object(parsed)
	if m == nil || field(m, "name") == "" {
		return nil, errors.New("Mealie-Einzelrezept wird nicht erkannt")
	}
	recipeServings := m["recipeServings"]
	if zeroNumber(recipeServings) {
		recipeServings = nil // Mealie stores 0 when servings are not given.
	}
	item := Recipe{Title: field(m, "name"), Summary: field(m, "description"),
		Servings: servings(recipeServings), SourceURL: field(m, "orgURL", "url"),
		Steps: recipeSteps(m["recipeInstructions"]), SourceFormat: "mealie-single-json",
		Losses: []string{"Mealie-IDs, Bilder, Werkzeuge und nicht unterstützte Profilfelder werden nicht übernommen"}}
	setIngredients(&item, m["recipeIngredient"], ingredientProfile{mealie: true,
		amountsHidden: truthy(object(m["settings"])["disableAmount"])})
	cook := m["performTime"] // current Mealie; cookTime is its legacy name
	if text(cook) == "" {
		cook = m["cookTime"]
	}
	setTimes(&item, m["prepTime"], cook)
	setTags(&item, m["tags"])
	clean, err := normalizeExternalRecipe(item)
	if err != nil {
		return nil, err
	}
	return []Recipe{clean}, nil
}

func ParseTandoorJSON(raw []byte) ([]Recipe, error) {
	parsed, err := decodeProfile(raw)
	if err != nil {
		return nil, err
	}
	m := object(parsed)
	if m == nil || field(m, "name") == "" {
		return nil, errors.New("Tandoor-Rezeptdatei wird nicht erkannt")
	}
	steps := m["steps"]
	if rows := array(steps); rows != nil {
		steps = ordered(rows)
	}
	item := Recipe{Title: field(m, "name"), Summary: field(m, "description"),
		Servings: servings(m["servings"]), SourceURL: field(m, "source_url", "sourceUrl"),
		Steps: recipeSteps(steps), SourceFormat: "tandoor-selected-json",
		Losses: []string{"Tandoor-IDs, Bilder und nicht unterstützte Organisationsfelder werden nicht übernommen"}}
	var notes []string
	if _, topLevel := m["ingredients"]; topLevel {
		// Hand-made files may list the ingredients beside the steps.
		item.Ingredients, notes = recipeIngredients(m["ingredients"], ingredientProfile{})
	} else {
		item.Ingredients, notes = tandoorStepIngredients(array(steps))
	}
	addLosses(&item, notes...)
	setTimes(&item, m["working_time"], m["waiting_time"])
	setTags(&item, m["keywords"])
	clean, err := normalizeExternalRecipe(item)
	if err != nil {
		return nil, err
	}
	return []Recipe{clean}, nil
}

func ParsePaprikaJSON(raw []byte) ([]Recipe, error) {
	parsed, err := decodeProfile(raw)
	if err != nil {
		return nil, err
	}
	m := object(parsed)
	if m == nil || field(m, "name") == "" {
		return nil, errors.New("Paprika-Rezeptdatei wird nicht erkannt")
	}
	item := Recipe{Title: field(m, "name"), Summary: field(m, "description"),
		Servings: servings(m["servings"]), SourceURL: field(m, "source_url"), SourceNote: field(m, "source"),
		Notes: field(m, "notes"), Steps: recipeSteps(m["directions"]), SourceFormat: "paprika-selected-json",
		Losses: []string{"Paprika-Bilder, interne IDs und nicht unterstützte Profilfelder werden nicht übernommen"}}
	setIngredients(&item, m["ingredients"], ingredientProfile{})
	setTimes(&item, m["prep_time"], m["cook_time"])
	setTags(&item, m["categories"])
	clean, err := normalizeExternalRecipe(item)
	if err != nil {
		return nil, err
	}
	return []Recipe{clean}, nil
}
