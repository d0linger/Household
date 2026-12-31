// Package web serves the embedded PWA and its authenticated API.
package web

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"household/internal/audit"
	"household/internal/auth"
	"household/internal/buildinfo"
	"household/internal/config"
	"household/internal/database"
	"household/internal/foodfacts"
	"household/internal/i18n"
	"household/internal/metrics"
	"household/internal/module"
	"household/internal/recipeimport"
	"household/internal/store"
	"household/internal/value"
	"household/internal/webpush"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed templates/*.html static/*
var files embed.FS

type requestKey int

const identityKey requestKey = 0
const nonceKey requestKey = 1
const csrfKey requestKey = 2
const traceKey requestKey = 3
const admissionKey requestKey = 4

type Server struct {
	Cfg           config.Config
	Pool          *pgxpool.Pool
	Auth          *auth.Service
	Store         *store.Store
	Push          *webpush.Service
	Log           *slog.Logger
	templates     *template.Template
	templatesEN   *template.Template
	assets        map[string]string
	shutting      atomic.Bool
	maintenance   maintenanceState
	policy        policyCache
	checks        optionalChecks
	readiness     readinessCache
	imageSlots    chan struct{}
	recipeFetcher recipeURLFetcher
}
type Page struct {
	Workspace    WorkspaceNavigation
	OfflineShell bool
	Title        string
	Locale       string
	LanguageTag  string
	ReturnTo     string
	User         auth.Identity
	CSRF         string
	Nonce        string
	Asset        map[string]string
	Modules      []module.Descriptor
	States       map[string]store.State
	Module       module.Descriptor
	Entity       module.Entity
	Records      []store.Record
	Record       store.Record
	References   map[string][]store.Record
	Error        string
	Success      string
	View         string
	Key          string
	Timezone     string
	Page         int
	Query        string
	Extra        any
	LoginName    string
	LoginFactor  string
	MFANotice    string
	Related      []Related
}
type Related struct {
	Entity  module.Entity
	Field   string
	Records []store.Record
}

func New(ctx context.Context, pool *pgxpool.Pool, cfg config.Config, mods []module.Descriptor, log *slog.Logger) (*Server, error) {
	if err := module.ValidateRegistry(mods); err != nil {
		return nil, err
	}
	provider, err := foodfacts.New(foodfacts.Config{
		Enabled:     cfg.FoodFactsEnabled,
		UserAgent:   cfg.FoodFactsUserAgent,
		Staging:     cfg.FoodFactsStaging,
		Development: !cfg.Production,
	})
	if err != nil {
		return nil, fmt.Errorf("configure optional product source: %w", err)
	}
	a, err := auth.New(pool, cfg)
	if err != nil {
		return nil, err
	}
	records := store.New(pool, mods)
	push, err := webpush.New(pool, a, records, cfg, log)
	if err != nil {
		return nil, fmt.Errorf("configure optional push service: %w", err)
	}
	ids := []string{}
	enabled := map[string]bool{}
	for _, m := range mods {
		ids = append(ids, m.ID)
		enabled[m.ID] = m.DefaultEnabled
	}
	if err = a.Bootstrap(ctx, ids, enabled); err != nil {
		return nil, err
	}
	s := &Server{Cfg: cfg, Pool: pool, Auth: a, Store: records, Push: push, Log: log, assets: map[string]string{}, imageSlots: make(chan struct{}, 2), recipeFetcher: recipeimport.NewFetcher()}
	s.configureOptionalChecks()
	s.Store.FuelOCREnabled = cfg.OCREnabled
	s.Store.FoodFacts = provider
	if err = s.Store.LoadStates(ctx); err != nil {
		return nil, err
	}
	entries, err := fs.ReadDir(files, "static")
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		b, err := files.ReadFile("static/" + entry.Name())
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(b)
		s.assets[entry.Name()] = "/assets/" + hex.EncodeToString(sum[:6]) + "/" + entry.Name()
	}
	s.templates, err = template.New("household").Funcs(template.FuncMap{"recordURL": workspaceRecordURL, "text": store.String, "qty": formatQuantity, "choice": formatChoice, "prev": func(v any) int64 { return store.Int(v) - 1 }, "next": func(v any) int64 { return store.Int(v) + 1 }, "integer": store.Int, "money": formatMoney, "formValue": formValue, "isTrue": func(v any) bool { b, _ := v.(bool); return b }, "selected": func(a, b any) bool { return store.String(a) == store.String(b) }, "enabled": func(states map[string]store.State, id string) bool { return states[id].State == "enabled" }, "moduleURL": func(m module.Descriptor) string {
		if m.ID == "pantry" {
			return "/m/pantry/stock"
		}
		if m.ID == "fuel" {
			return "/m/fuel/workspace/overview"
		}
		if m.ID == "expenses" {
			return "/m/expenses/workspace/overview"
		}
		if m.ID == "chores" {
			return "/m/chores/workspace/today"
		}
		if m.ID == "documents" {
			return "/m/documents/workspace/inbox"
		}
		if m.ID == "meters" {
			return "/m/meters/workspace/overview"
		}
		return "/m/" + m.ID + "/" + m.Entities[0].ID
	}, "dict": dict, "list": func(values ...any) []any { return values }, "hasPrefix": strings.HasPrefix, "icon": func(asset map[string]string, name string) string { return asset["icons.svg"] + "#" + name }}).Funcs(localizedTemplateFuncs("de")).ParseFS(files, "templates/*.html")
	if err != nil {
		return nil, err
	}
	s.templatesEN, err = s.templates.Clone()
	if err != nil {
		return nil, err
	}
	s.templatesEN.Funcs(localizedTemplateFuncs("en"))
	return s, nil
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	s.registerPlanningExtensionRoutes(mux)
	mux.Handle("GET /api/v1/planning/{plan}/meals/{meal}/notifications", s.require(s.planningNotificationsAPI))
	mux.Handle("POST /api/v1/planning/{plan}/meals/{meal}/notifications", s.require(s.planningNotificationsAPI))
	s.registerFinanceRoutes(mux)
	s.registerChoreRoutes(mux)
	s.registerEnergyRoutes(mux)
	s.registerDocumentRoutes(mux)
	s.registerSecurityRoutes(mux)
	mux.HandleFunc("POST /language", s.language)
	mux.Handle("POST /settings/language", s.require(s.language))
	mux.Handle("GET /api/v1/core/preferences", s.require(s.getPreferences))
	mux.HandleFunc("GET /health/live", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, map[string]bool{"alive": true}) })
	mux.HandleFunc("GET /health/ready", s.ready)
	mux.HandleFunc("GET /metrics", s.metrics)
	mux.HandleFunc("GET /assets/{hash}/{name}", s.asset)
	mux.HandleFunc("GET /sw.js", s.serviceWorker)
	mux.HandleFunc("GET /manifest.webmanifest", s.manifest)
	mux.HandleFunc("GET /offline", s.offline)
	mux.HandleFunc("GET /offline/shopping", s.offlineShopping)
	mux.HandleFunc("GET /offline/recipes", s.offlineRecipes)
	mux.HandleFunc("GET /login", s.loginPage)
	mux.HandleFunc("POST /login", s.login)
	mux.Handle("GET /{$}", s.require(s.home))
	mux.Handle("GET /api/v1/core/today", s.require(s.todayAPI))
	mux.Handle("GET /m/{module}/manage", s.require(s.moduleContract(s.workspaceManage)))
	mux.Handle("GET /change-password", s.require(s.passwordPage))
	mux.Handle("POST /change-password", s.require(s.password))
	mux.Handle("POST /logout", s.require(s.logout))
	mux.Handle("GET /settings", s.require(s.settings))
	mux.Handle("GET /settings/modules", s.require(s.settings))
	mux.Handle("POST /settings/modules/{module}", s.require(s.setModule))
	mux.Handle("GET /settings/security", s.require(s.securityPage))
	mux.Handle("POST /settings/security/totp/setup", s.require(s.setupTOTP))
	mux.Handle("POST /settings/security/totp/enable", s.require(s.enableTOTP))
	mux.Handle("POST /settings/security/sessions/{id}/revoke", s.require(s.revokeSession))
	mux.Handle("GET /settings/users", s.require(s.usersPage))
	mux.Handle("GET /settings/audit", s.require(s.auditPage))
	mux.Handle("GET /api/v1/core/audit", s.require(s.auditAPI))
	mux.Handle("POST /settings/users", s.require(s.createUser))
	mux.Handle("POST /settings/users/{id}", s.require(s.updateUser))
	mux.Handle("POST /settings/modules/{module}/purge", s.require(s.requestPurge))
	mux.Handle("GET /search", s.require(s.searchPage))
	mux.Handle("GET /notifications", s.require(s.notifications))
	mux.Handle("POST /notifications/{id}/read", s.require(s.readNotification))
	mux.Handle("POST /notifications/{id}/dismiss", s.require(s.dismissNotification))
	mux.Handle("GET /api/v1/core/bootstrap", s.require(s.bootstrap))
	mux.Handle("GET /m/expenses/editor", s.require(s.expenseEditorPage))
	mux.Handle("GET /api/v1/expenses/editor", s.require(s.expenseEditorAPI))
	mux.Handle("POST /api/v1/expenses/editor", s.require(s.expenseEditorAPI))
	mux.Handle("GET /m/recipes/new", s.require(s.recipeWorkspacePage))
	mux.Handle("GET /m/recipes/find", s.require(s.recipeFindPage))
	mux.Handle("GET /m/recipes/import-review", s.require(s.recipeImportPage))
	mux.Handle("GET /m/recipes/recipes/{id}/insights", s.require(s.recipeInsightsPage))
	mux.Handle("GET /api/v1/recipes/device-context", s.require(s.recipeDeviceContextAPI))
	mux.Handle("GET /api/v1/recipes/discover", s.require(s.recipeDiscoverAPI))
	mux.Handle("POST /api/v1/recipe-imports/previews", s.require(s.recipeImportPreviewCreate))
	mux.Handle("GET /api/v1/recipe-imports/previews/{batch}", s.require(s.recipeImportPreviewGet))
	mux.Handle("POST /api/v1/recipe-imports/previews/{batch}/rows/{row}/confirm", s.require(s.recipeImportConfirm))
	mux.Handle("GET /api/v1/recipes/{id}/portable", s.require(s.recipePortableExport))
	mux.Handle("GET /api/v1/recipes/{id}/insights", s.require(s.recipeInsightsGet))
	mux.Handle("PUT /api/v1/recipes/{id}/profile", s.require(s.recipeProfilePut))
	mux.Handle("PUT /api/v1/recipes/catalog/{id}/substitutions", s.require(s.recipeSubstitutionsPut))
	mux.Handle("PUT /api/v1/recipes/catalog/{id}/density", s.require(s.recipeDensityPut))
	mux.Handle("PUT /api/v1/recipes/catalog/{id}/shopping-binding", s.require(s.recipeShoppingBindingPut))
	mux.Handle("GET /api/v1/recipes/{id}/read-snapshot", s.require(s.recipeReadSnapshotGet))
	mux.Handle("GET /m/recipes/recipes/{id}/workspace", s.require(s.recipeWorkspacePage))
	mux.Handle("POST /api/v1/recipes/workspace", s.require(s.recipeWorkspace))
	mux.Handle("GET /api/v1/recipes/{id}/workspace", s.require(s.recipeWorkspace))
	mux.Handle("POST /api/v1/recipes/{id}/workspace", s.require(s.recipeWorkspace))
	mux.Handle("GET /api/v1/recipes/{id}/versions", s.require(s.recipeVersions))
	mux.Handle("GET /api/v1/recipes/{id}/versions/{version}", s.require(s.recipeVersions))
	mux.Handle("GET /m/recipes/cooking", s.require(s.cookingPage))
	mux.Handle("GET /m/recipes/cook/{source}", s.require(s.cookingPage))
	mux.Handle("GET /m/recipes/cooking/{session}", s.require(s.cookingPage))
	mux.Handle("GET /m/recipes/cooking/history/{history}", s.require(s.cookingPage))
	mux.Handle("GET /m/recipes/cooking/history/{history}/stock", s.require(s.cookingStockPage))
	mux.Handle("GET /m/pantry/cooking-stock/{posting}", s.require(s.cookingStockPage))
	mux.Handle("GET /api/v1/cooking", s.require(s.cookingAPI))
	mux.Handle("POST /api/v1/cooking", s.require(s.cookingAPI))
	mux.Handle("GET /api/v1/cooking/source/{source}", s.require(s.cookingAPI))
	mux.Handle("GET /api/v1/cooking/history", s.require(s.cookingAPI))
	mux.Handle("GET /api/v1/cooking/history/{history}", s.require(s.cookingAPI))
	mux.Handle("GET /api/v1/cooking/history/{history}/stock", s.require(s.cookingStockAPI))
	mux.Handle("POST /api/v1/cooking/history/{history}/stock", s.require(s.cookingStockAPI))
	mux.Handle("GET /api/v1/pantry/cooking-stock/{posting}", s.require(s.cookingStockAPI))
	mux.Handle("GET /api/v1/cooking/{session}", s.require(s.cookingAPI))
	mux.Handle("POST /api/v1/cooking/{session}", s.require(s.cookingAPI))
	mux.Handle("GET /m/mealplan/workspace/{plan}", s.require(s.planningPage))
	mux.Handle("GET /m/mealplan/demand/{plan}", s.require(s.planningDemandPage))
	mux.Handle("GET /planning-purchases", s.require(s.planningPurchasesPage))
	mux.Handle("GET /m/mealplan/reservations/{plan}/{meal}", s.require(s.reservationPage))
	mux.Handle("GET /api/v1/planning/source/{source}", s.require(s.planningAPI))
	mux.Handle("GET /api/v1/planning/suggestions", s.require(s.planningSuggestionsAPI))
	mux.Handle("GET /api/v1/planning-purchases/preview", s.require(s.planningPurchasesAPI))
	mux.Handle("GET /api/v1/planning-purchases/scope", s.require(s.planningPurchasesAPI))
	mux.Handle("POST /api/v1/planning-purchases/sync", s.require(s.planningPurchasesAPI))
	mux.Handle("POST /api/v1/planning-purchases/control", s.require(s.planningPurchasesAPI))
	mux.Handle("GET /api/v1/planning-purchases/operations/{operation}", s.require(s.planningPurchasesAPI))
	mux.Handle("GET /api/v1/planning-purchases/destinations/{list}", s.require(s.planningPurchasesAPI))
	mux.Handle("GET /api/v1/planning/{plan}", s.require(s.planningAPI))
	mux.Handle("POST /api/v1/planning/{plan}", s.require(s.planningAPI))
	mux.Handle("GET /api/v1/planning/{plan}/meals/{meal}", s.require(s.planningAPI))
	mux.Handle("GET /api/v1/planning/{plan}/meals/{meal}/components/{component}", s.require(s.planningAPI))
	mux.Handle("GET /api/v1/planning/{plan}/meals/{meal}/components/{component}/source", s.require(s.planningAPI))
	mux.Handle("GET /api/v1/planning/{plan}/meals/{meal}/reservations", s.require(s.reservationAPI))
	mux.Handle("POST /api/v1/planning/{plan}/meals/{meal}/reservations", s.require(s.reservationAPI))
	mux.Handle("GET /api/v1/planning/{plan}/meals/{meal}/reservation-lots/{lot}", s.require(s.reservationAPI))
	mux.Handle("POST /api/v1/planning/{plan}/meals/{meal}/reservations/{reservation}/release", s.require(s.reservationAPI))
	mux.Handle("GET /api/v1/core/search", s.require(s.searchAPI))
	mux.Handle("GET /api/v1/core/references/{module}/{entity}", s.require(s.moduleContract(s.referencesAPI)))
	mux.Handle("GET /api/v1/core/reference-options/{module}/{entity}", s.require(s.moduleContract(s.referenceOptions)))
	mux.Handle("GET /api/v1/core/reference-options/{module}/{entity}/{id}", s.require(s.moduleContract(s.referenceOptions)))
	mux.Handle("GET /api/v1/shopping/lists/{id}/items", s.require(s.shoppingItems))
	mux.Handle("GET /api/v1/shopping/lists/{id}/repurchase", s.require(s.shoppingRepurchase))
	mux.Handle("POST /api/v1/shopping/lists/{id}/repurchase", s.require(s.shoppingRepurchase))
	mux.Handle("GET /m/shopping/lists/{id}/barcode", s.require(s.shoppingBarcodePage))
	mux.Handle("GET /api/v1/shopping/lists/{id}/barcode", s.require(s.shoppingBarcodeAPI))
	mux.Handle("POST /api/v1/shopping/lists/{id}/barcode/{intent}", s.require(s.shoppingBarcodeAPI))
	mux.Handle("GET /m/shopping/lists/{id}/checkout", s.require(s.shoppingCheckoutPage))
	mux.Handle("GET /api/v1/shopping/lists/{id}/checkout", s.require(s.shoppingCheckout))
	mux.Handle("POST /api/v1/shopping/lists/{id}/checkout", s.require(s.shoppingCheckout))
	mux.Handle("GET /api/v1/shopping/items/{id}", s.require(s.shoppingItem))
	mux.Handle("GET /api/v1/shopping/items/{id}/merge-preview", s.require(s.shoppingMergePreview))
	mux.Handle("GET /m/pantry/stock", s.require(s.pantryPage))
	mux.Handle("GET /m/pantry/leftovers", s.require(s.pantryExtensionPage))
	mux.Handle("GET /m/pantry/leftovers/{lot}", s.require(s.pantryExtensionPage))
	mux.Handle("GET /m/pantry/food-facts", s.require(s.pantryExtensionPage))
	mux.Handle("GET /m/pantry/scans", s.require(s.pantryExtensionPage))
	mux.HandleFunc("GET /offline/scans", s.offlinePantryScans)
	mux.Handle("GET /api/v1/pantry/extensions/context", s.require(s.pantryExtensionsContextAPI))
	mux.Handle("GET /api/v1/pantry/leftovers/context", s.require(s.pantryLeftoversAPI))
	mux.Handle("GET /api/v1/pantry/lots/{lot}/prepared", s.require(s.pantryPreparedLotAPI))
	mux.Handle("POST /api/v1/pantry/leftovers/preview", s.require(s.pantryLeftoversAPI))
	mux.Handle("POST /api/v1/pantry/leftovers/execute", s.require(s.pantryLeftoversAPI))
	mux.Handle("GET /api/v1/pantry/leftovers/operations/{key}", s.require(s.pantryLeftoversAPI))
	mux.Handle("POST /api/v1/pantry/leftovers/operations/{key}/abandon", s.require(s.pantryLeftoversAPI))
	mux.Handle("POST /api/v1/pantry/extensions/food-facts/lookup", s.require(s.pantryFoodFactsAPI))
	mux.Handle("POST /api/v1/pantry/extensions/food-facts/preview", s.require(s.pantryFoodFactsAPI))
	mux.Handle("POST /api/v1/pantry/extensions/food-facts/execute", s.require(s.pantryFoodFactsAPI))
	mux.Handle("GET /api/v1/pantry/extensions/food-facts/operations/{key}", s.require(s.pantryFoodFactsAPI))
	mux.Handle("POST /api/v1/pantry/extensions/food-facts/operations/{key}/abandon", s.require(s.pantryFoodFactsAPI))
	mux.Handle("GET /api/v1/pantry/extensions/food-facts/provenance/{product}", s.require(s.pantryFoodFactsAPI))
	mux.Handle("GET /m/fuel/overview", s.require(s.fuelContract(s.fuelOverviewPage)))
	mux.Handle("GET /api/v1/fuel/overview", s.require(s.fuelContract(s.fuelOverviewAPI)))
	mux.Handle("GET /m/fuel/workspace/{pane}", s.require(s.fuelContract(s.fuelModulePage)))
	mux.Handle("GET /api/v1/fuel/module", s.require(s.fuelContract(s.fuelModuleWorkspaceAPI)))
	mux.Handle("GET /api/v1/fuel/module/records/{entity}/{id}", s.require(s.fuelContract(s.fuelModuleRecordAPI)))
	mux.Handle("GET /api/v1/fuel/module/export", s.require(s.fuelContract(s.fuelModuleExportAPI)))
	mux.Handle("POST /api/v1/fuel/module/preview", s.require(s.fuelContract(s.fuelModulePreviewAPI)))
	mux.Handle("POST /api/v1/fuel/module/execute", s.require(s.fuelContract(s.fuelModuleExecuteAPI)))
	mux.Handle("GET /api/v1/fuel/module/operations/{key}", s.require(s.fuelContract(s.fuelModuleOperationStatusAPI)))
	mux.Handle("POST /api/v1/fuel/module/operations/{key}/abandon", s.require(s.fuelContract(s.fuelModuleAbandonAPI)))
	for _, entity := range []string{"charging_sessions", "trips", "odometer_observations", "vehicle_costs", "maintenance_plans", "maintenance_events"} {
		mux.Handle("GET /m/fuel/"+entity+"/{id}", s.require(s.fuelContract(func(w http.ResponseWriter, r *http.Request) {
			r.SetPathValue("entity", entity)
			s.fuelModuleFactPage(w, r)
		})))
	}
	mux.Handle("GET /m/pantry/recipe-suggestions", s.require(s.pantrySuggestionsPage))
	mux.Handle("GET /api/v1/pantry/recipe-suggestions", s.require(s.pantrySuggestionsAPI))
	mux.Handle("GET /m/pantry/priority", s.require(s.pantryDailyPage))
	mux.Handle("GET /m/pantry/waste", s.require(s.pantryWastePage))
	mux.Handle("GET /m/pantry/lots/{lot}/waste", s.require(s.pantryWastePage))
	mux.Handle("GET /api/v1/pantry/waste", s.require(s.pantryWasteAPI))
	mux.Handle("GET /api/v1/pantry/lots/{lot}/waste", s.require(s.pantryWasteAPI))
	mux.Handle("POST /api/v1/pantry/lots/{lot}/waste", s.require(s.pantryWasteAPI))
	mux.Handle("GET /m/pantry/consume/{lot}", s.require(s.pantryDailyPage))
	mux.Handle("GET /m/pantry/batches", s.require(s.pantryBatchPage))
	mux.Handle("GET /m/pantry/batches/receipts/{receipt}", s.require(s.pantryBatchPage))
	mux.Handle("GET /m/pantry/replenish/{id}", s.require(s.pantryReplenishmentPage))
	mux.Handle("GET /api/v1/pantry/stock", s.require(s.pantryStock))
	mux.Handle("GET /api/v1/pantry/products/{id}/lots", s.require(s.pantryLots))
	mux.Handle("GET /api/v1/pantry/products/{id}/replenish", s.require(s.pantryReplenishmentAPI))
	mux.Handle("GET /api/v1/pantry/lots/{lot}/consume", s.require(s.pantryConsumptionAPI))
	mux.Handle("POST /api/v1/pantry/lots/{lot}/consume", s.require(s.pantryConsumptionAPI))
	mux.Handle("GET /api/v1/pantry/operations/{operation}", s.require(s.pantryConsumptionAPI))
	mux.Handle("GET /api/v1/pantry/lookup", s.require(s.pantryConsumptionAPI))
	mux.Handle("GET /api/v1/pantry/batches/drafts", s.require(s.pantryBatchAPI))
	mux.Handle("GET /api/v1/pantry/batches/drafts/{draft}", s.require(s.pantryBatchAPI))
	mux.Handle("PUT /api/v1/pantry/batches/drafts/{draft}", s.require(s.pantryBatchAPI))
	mux.Handle("POST /api/v1/pantry/batches/drafts/{draft}/discard", s.require(s.pantryBatchAPI))
	mux.Handle("POST /api/v1/pantry/batches/drafts/{draft}/post", s.require(s.pantryBatchAPI))
	mux.Handle("GET /api/v1/pantry/batches/receipts/{receipt}", s.require(s.pantryBatchAPI))
	mux.Handle("GET /api/v1/pantry/batches/intake-state", s.require(s.pantryBatchAPI))
	mux.Handle("GET /api/v1/pantry/batches/inventory-lots", s.require(s.pantryInventoryAPI))
	mux.Handle("GET /api/v1/pantry/priority", s.require(s.pantryPriorityAPI))
	mux.Handle("GET /api/v1/ingredient-catalog/{catalog}", s.require(s.ingredientCatalogAPI))
	mux.Handle("POST /api/v1/ingredient-catalog/{catalog}/binding", s.require(s.ingredientCatalogAPI))
	mux.Handle("GET /api/v1/planning/{plan}/demand/preview", s.require(s.planningDemandAPI))
	mux.Handle("POST /api/v1/planning/{plan}/meals/{meal}/components/{component}/ingredients/{ingredient}/binding", s.require(s.planningDemandAPI))
	mux.Handle("GET /api/v1/recipes/{id}/pantry-comparison", s.require(s.recipePantryAPI))
	mux.Handle("GET /m/recipes/catalog/{catalog}", s.require(s.ingredientPage))
	mux.Handle("GET /m/recipes/recipes/{id}/pantry", s.require(s.ingredientPage))
	mux.Handle("POST /api/v1/core/preferences", s.require(s.preferences))
	mux.Handle("GET /api/v1/shopping/extensions/context", s.require(s.shoppingExtensionsContextAPI))
	mux.Handle("GET /api/v1/shopping/lists/{id}/notification-preferences", s.require(s.shoppingNotificationPreferenceAPI))
	mux.Handle("PUT /api/v1/shopping/lists/{id}/notification-preferences", s.require(s.shoppingNotificationPreferenceAPI))
	mux.Handle("GET /api/v1/shopping/notification-preferences", s.require(s.shoppingNotificationOverviewAPI))
	mux.Handle("POST /api/v1/shopping/offline-snapshots", s.require(s.shoppingOfflineSnapshotAPI))
	mux.Handle("GET /api/v1/core/push/context", s.require(s.pushContextAPI))
	s.registerNotificationRoutes(mux)
	mux.Handle("GET /api/v1/core/push/subscriptions", s.require(s.pushSubscriptionsAPI))
	mux.Handle("POST /api/v1/core/push/subscriptions", s.require(s.pushSubscriptionsAPI))
	// A withdrawal is a POST with a JSON body, never a DELETE: the page's request helper sends its CSRF token only with
	// a body, and a server without this route refuses it. A page of the previous release sends a DELETE without a token;
	// with no route it gets the mux's 404, not the 403 that it would take for a lost sign-in.
	mux.Handle("POST /api/v1/core/push/subscriptions/{id}/withdrawal", s.require(s.pushWithdrawalAPI))
	mux.Handle("GET /m/{module}/{entity}", s.require(s.moduleContract(s.modulePage)))
	mux.Handle("GET /m/{module}/reports", s.require(s.moduleContract(s.reportPage)))
	mux.Handle("GET /m/{module}/{entity}/{id}", s.require(s.moduleContract(s.detailPage)))
	mux.Handle("GET /api/v1/m/{module}/{entity}", s.require(s.moduleContract(s.listRecords)))
	mux.Handle("POST /api/v1/m/{module}/{entity}", s.require(s.moduleContract(s.createRecord)))
	mux.Handle("GET /api/v1/m/{module}/{entity}/{id}", s.require(s.moduleContract(s.getRecord)))
	mux.Handle("PATCH /api/v1/m/{module}/{entity}/{id}", s.require(s.moduleContract(s.updateRecord)))
	mux.Handle("DELETE /api/v1/m/{module}/{entity}/{id}", s.require(s.moduleContract(s.deleteRecord)))
	mux.Handle("POST /api/v1/m/{module}/{entity}/{id}/actions/{action}", s.require(s.moduleContract(s.actionRecord)))
	mux.Handle("GET /api/v1/m/{module}/reports/summary", s.require(s.moduleContract(s.report)))
	mux.Handle("GET /api/v1/m/{module}/{entity}/export.csv", s.require(s.moduleContract(s.exportCSV)))
	mux.Handle(csvImportPattern, s.require(s.moduleContract(s.importCSV)))
	mux.Handle("POST /api/v1/core/imports/{module}/{entity}/{id}/confirm", s.require(s.moduleContract(s.confirmImport)))
	mux.Handle("GET /api/v1/m/{module}/{entity}/{id}/attachments", s.require(s.moduleContract(s.attachmentList)))
	mux.Handle("POST /api/v1/m/{module}/{entity}/{id}/attachments", s.require(s.moduleContract(s.upload)))
	mux.Handle("GET /attachments/{id}", s.require(s.download))
	mux.Handle("GET /attachments/{id}/preview", s.require(s.download))
	mux.Handle("GET /capture/{id}", s.require(s.capturePage))
	mux.Handle("POST /capture/{id}/confirm", s.require(s.confirmCapture))
	s.registerBackupRoutes(mux)
	s.registerExportRoutes(mux)
	mux.HandleFunc("GET /maintenance/status", s.maintenanceStatus)
	return s.middleware(s.maintenanceGate(s.unknownPages(mux)))
}

func (s *Server) Stop() { s.shutting.Store(true) }

// readinessTTL bounds how often the unauthenticated readiness route may run the
// schema check, whatever the probe rate.
const readinessTTL = 5 * time.Second

// readinessCache lets at most one schema check run at a time and shares its
// result for readinessTTL, so unauthenticated probes cannot multiply queries
// on the shared application pool. Probes never run the contract inspection:
// WatchReadiness runs it in the background and publishes its verdict.
type readinessCache struct {
	once    sync.Once
	slot    chan struct{} // a one-slot lock a waiting probe can abandon
	checked time.Time
	ready   bool
	failing bool // a failed schema check is logged once until a check passes
	// verdict is the latest completed contract inspection, nil until one has
	// completed. Only WatchReadiness writes it; watching keeps that single.
	verdict  atomic.Pointer[contractVerdict]
	watching atomic.Bool
	// Tests replace the database checks; nil uses the database package.
	checkSchemas     func(context.Context) error
	inspectContracts func(context.Context) error
}

// readinessHook lets tests observe a probe about to wait for ("waiting") and
// holding ("acquired") the readiness slot; it is nil in production.
var readinessHook func(stage string)

func (s *Server) databaseReady(ctx context.Context) bool {
	s.readiness.once.Do(func() { s.readiness.slot = make(chan struct{}, 1) })
	// A probe that disconnects stops waiting; the running schema check, which
	// does not depend on any one probe, still completes and fills the cache.
	if readinessHook != nil {
		readinessHook("waiting")
	}
	select {
	case s.readiness.slot <- struct{}{}:
	case <-ctx.Done():
		return false
	}
	defer func() { <-s.readiness.slot }()
	if readinessHook != nil {
		readinessHook("acquired")
	}
	// select may pick the free slot although the probe was already canceled.
	// Until the latest completed contract inspection passed, a probe answers
	// without touching the database; it never waits for an inspection.
	if ctx.Err() != nil || !s.contractsPassed() {
		return false
	}
	if s.readiness.checked.IsZero() || time.Since(s.readiness.checked) >= readinessTTL {
		// The shared result must not depend on one probe's connection lifetime.
		check, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		err := s.checkSchemas(check)
		cancel()
		s.readiness.ready, s.readiness.checked = err == nil, time.Now()
		if err != nil && !s.readiness.failing {
			s.Log.Warn("readiness: schema check failed", "error", err)
		}
		s.readiness.failing = err != nil
	}
	// The shared result stays cached for other probes; a probe that went away
	// during the check is not reported ready, nor is one whose contract
	// verdict a completed inspection withdrew meanwhile.
	return s.readiness.ready && s.contractsPassed() && ctx.Err() == nil
}

func (s *Server) checkSchemas(ctx context.Context) error {
	if s.readiness.checkSchemas != nil {
		return s.readiness.checkSchemas(ctx)
	}
	return database.CheckSchemas(ctx, s.Pool)
}

func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	// Shutdown can begin while the schema check runs: check it again.
	if s.shutting.Load() || s.maintenance.active.Load() || !s.databaseReady(r.Context()) || s.shutting.Load() {
		writeJSON(w, 503, map[string]string{"status": "unavailable"})
		return
	}
	// The public probe names only the release, never the source revision.
	writeJSON(w, 200, map[string]string{"status": "ready", "version": buildinfo.Release()})
}
func (s *Server) metrics(w http.ResponseWriter, r *http.Request) {
	if s.Cfg.MetricsToken == "" || !hmac.Equal([]byte(s.Cfg.MetricsToken), []byte(r.Header.Get("X-Metrics-Token"))) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	if err := metrics.Default.Write(w, s.metricGauges(r.Context())); err != nil {
		s.Log.Debug("metrics response interrupted", "request_id", trace(r))
	}
}

func (s *Server) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		requestID := value.UUID()
		nonce := auth.RandomToken()
		ctx := context.WithValue(r.Context(), nonceKey, nonce)
		ctx = context.WithValue(ctx, traceKey, requestID)
		ctx = audit.WithRequest(ctx, requestID)
		ctx = context.WithValue(ctx, admissionKey, &admission{})
		r = r.WithContext(ctx)
		// The authenticated archive upload streams under its own limit.
		if !archiveUpload(r) {
			r.Body = http.MaxBytesReader(w, r.Body, 12<<20)
		}
		defer func() {
			if r.MultipartForm != nil {
				_ = r.MultipartForm.RemoveAll()
			}
		}()
		w.Header().Set("X-Request-ID", requestID)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=()")
		// No cross-origin window keeps a reference, and no other site embeds a
		// response (both are XS-leak hardening on top of SameSite cookies).
		w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'nonce-"+nonce+"'; style-src 'self'; img-src 'self' blob:; font-src 'self'; connect-src 'self'; worker-src 'self'; manifest-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		w.Header().Set("Cache-Control", "no-store")
		if s.Cfg.Production {
			w.Header().Set("Strict-Transport-Security", "max-age=31536000")
		}
		recorder := &response{ResponseWriter: w, status: 200}
		defer func() {
			if recovered := recover(); recovered != nil {
				if err, ok := recovered.(error); ok && errors.Is(err, http.ErrAbortHandler) {
					panic(recovered) // net/http aborts the connection without logging
				}
				// The panic value may hold request data; log only its type and call path.
				s.Log.Error("request panic", "request_id", requestID, "route", r.Pattern, "panic_type", fmt.Sprintf("%T", recovered), "call_path", callPath())
				metrics.Default.Inc("household_http_panics_total")
				if !recorder.wrote {
					http.Error(recorder, i18n.Text(requestLocale(r), "Interner Fehler"), 500)
				}
			}
			s.Log.Info("http request", "request_id", requestID, "method", r.Method, "route", r.Pattern, "status", recorder.status, "duration_ms", time.Since(started).Milliseconds())
			metrics.Default.ObserveRequest(r.Method, r.Pattern, recorder.status, time.Since(started))
		}()
		if !strings.HasPrefix(r.URL.Path, "/health/") {
			origin, _ := url.Parse(s.Cfg.Origin)
			if r.Host != origin.Host {
				http.Error(recorder, i18n.Text(requestLocale(r), "Unbekannter Host"), http.StatusBadRequest)
				return
			}
			if s.Cfg.Production && !s.isHTTPS(r) {
				http.Error(recorder, i18n.Text(requestLocale(r), "HTTPS erforderlich"), http.StatusBadRequest)
				return
			}
		}
		// A share from another app arrives as a browser-made POST /share with no
		// page origin; its fallback handler reads nothing and only redirects.
		if r.Method != "GET" && r.Method != "HEAD" && r.URL.Path != "/share" {
			if origin := r.Header.Get("Origin"); origin != "" && origin != s.Cfg.Origin {
				http.Error(recorder, i18n.Text(requestLocale(r), "Ungültiger Ursprung"), http.StatusForbidden)
				return
			}
			if site := r.Header.Get("Sec-Fetch-Site"); site == "cross-site" {
				http.Error(recorder, i18n.Text(requestLocale(r), "Ungültige Anfrage"), http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(recorder, r)
	})
}

type response struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (w *response) WriteHeader(status int) {
	if !w.wrote {
		w.status, w.wrote = status, true
	}
	w.ResponseWriter.WriteHeader(status)
}
func (w *response) Write(b []byte) (int, error) { w.wrote = true; return w.ResponseWriter.Write(b) }

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *response) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// callPath lists the panicking frames as function and file:line only. Unlike
// debug.Stack it omits argument words, which can carry request data.
func callPath() string {
	pcs := make([]uintptr, 32)
	frames := runtime.CallersFrames(pcs[:runtime.Callers(3, pcs)])
	var path strings.Builder
	origin := false
	for {
		frame, more := frames.Next()
		// Skip the runtime's own panic frames above the panicking function.
		if origin = origin || !strings.HasPrefix(frame.Function, "runtime."); origin {
			fmt.Fprintf(&path, "%s %s:%d\n", frame.Function, frame.File, frame.Line)
		}
		if !more {
			return path.String()
		}
	}
}

func (s *Server) trusted(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	for _, network := range s.Cfg.TrustedProxies {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}
func (s *Server) isHTTPS(r *http.Request) bool {
	return r.TLS != nil || s.trusted(r) && r.Header.Get("X-Forwarded-Proto") == "https"
}
func (s *Server) clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return "unknown"
	}
	if !s.trusted(r) {
		return host
	}
	parts := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for j := len(parts) - 1; j >= 0; j-- {
		ip := net.ParseIP(strings.TrimSpace(parts[j]))
		if ip == nil {
			continue
		}
		trusted := false
		for _, n := range s.Cfg.TrustedProxies {
			if n.Contains(ip) {
				trusted = true
				break
			}
		}
		if !trusted {
			return ip.String()
		}
	}
	return host
}
func (s *Server) cookieName() string {
	if s.Cfg.Production {
		return "__Host-household"
	}
	return "household_dev"
}
func (s *Server) setCookie(w http.ResponseWriter, raw string, id auth.Identity) {
	http.SetCookie(w, s.cookie(s.cookieName(), raw, max(1, int(time.Until(id.ExpiresAt).Seconds())), id.ExpiresAt))
}
func (s *Server) cookie(name, raw string, age int, expires time.Time) *http.Cookie {
	c := &http.Cookie{Name: name, Value: raw, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: age, Expires: expires} // #nosec G124 -- production is always Secure; only explicit HTTP development relaxes it below
	// security: HTTP cookies are allowed solely in explicitly selected local development.
	if !s.Cfg.Production && !strings.HasPrefix(s.Cfg.Origin, "https://") {
		c.Secure = false
	}
	return c
}
func (s *Server) writeBytes(w http.ResponseWriter, r *http.Request, data []byte) {
	if _, err := w.Write(data); err != nil {
		s.Log.Debug("response interrupted", "request_id", trace(r))
	}
}

// downloadRate is the slowest throughput a prepared download is given time
// for: 30 seconds plus one second per downloadRate bytes.
const downloadRate = 256 << 10

// writeDownload sends a download that was built in memory. The server write
// timeout runs from the request headers and so includes the build time; a
// prepared body instead gets a fresh deadline scaled to its size, so a slow
// but progressing connection completes while a stalled one is still cut off.
// Callers release the store gate first. The restore drain admission ends here
// too: sending prepared bytes no longer touches the database.
func (s *Server) writeDownload(w http.ResponseWriter, r *http.Request, data []byte) {
	s.startDownload(w, r, len(data))
	s.writeBytes(w, r, data)
}

// writeDownloadBuffer sends a download that was built in a downloadBuffer, as
// writeDownload does.
func (s *Server) writeDownloadBuffer(w http.ResponseWriter, r *http.Request, data *downloadBuffer) {
	s.startDownload(w, r, data.Len())
	if _, err := data.WriteTo(w); err != nil {
		s.Log.Debug("response interrupted", "request_id", trace(r))
	}
}

// startDownload ends the restore drain admission, gives a prepared body of
// size bytes its own send deadline and announces its length.
func (s *Server) startDownload(w http.ResponseWriter, r *http.Request, size int) {
	releaseAdmission(r)
	deadline := 30*time.Second + time.Duration(size/downloadRate)*time.Second
	if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(deadline)); err != nil {
		s.Log.Warn("download write deadline unchanged", "request_id", trace(r), "error", err)
	}
	w.Header().Set("Content-Length", strconv.Itoa(size))
}
func identity(r *http.Request) auth.Identity {
	id, _ := r.Context().Value(identityKey).(auth.Identity)
	return id
}
func trace(r *http.Request) string { s, _ := r.Context().Value(traceKey).(string); return s }

func (s *Server) require(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(s.cookieName())
		if err != nil {
			s.authRequired(w, r)
			return
		}
		id, err := s.Auth.Resolve(r.Context(), cookie.Value, r.Method == "GET" && !strings.HasPrefix(r.URL.Path, "/api/"))
		if errors.Is(err, auth.ErrSession) {
			s.authRequired(w, r)
			return
		}
		if err != nil {
			s.fail(w, r, err)
			return
		}
		s.Store.Gate.RLock()
		stateErr := s.Store.LoadStates(r.Context())
		s.Store.Gate.RUnlock()
		if stateErr != nil {
			s.fail(w, r, stateErr)
			return
		}
		if id.Renewed {
			s.setCookie(w, cookie.Value, id)
		}
		ctx := context.WithValue(r.Context(), identityKey, id)
		ctx = audit.WithActor(ctx, id.UserID, id.HouseholdID)
		ctx = context.WithValue(ctx, csrfKey, s.Auth.CSRF(cookie.Value, "session"))
		r = r.WithContext(ctx)
		r, err = s.accountLocale(r, id)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if id.MustChange && r.URL.Path != "/change-password" && r.URL.Path != "/logout" && r.URL.Path != "/settings/language" {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				writeJSON(w, 403, map[string]string{"error": i18n.Text(requestLocale(r), "Passwortwechsel erforderlich")})
			} else {
				http.Redirect(w, r, "/change-password", http.StatusSeeOther)
			}
			return
		}
		if s.enforceSecurityPolicy(w, r, id) {
			return
		}
		// net/http removes the temporary files of the request it served, not
		// those of a copy like this one: remove the files of a multipart body
		// parsed here or by the handler before the parse slot is free again.
		var slot chan struct{}
		defer func() {
			if r.MultipartForm != nil {
				_ = r.MultipartForm.RemoveAll()
			}
			if slot != nil {
				<-slot
			}
		}()
		if r.Method != "GET" && r.Method != "HEAD" {
			// Members who cannot write parse their forms under slots of their
			// own: their stalled bodies must not hold the form slots of members
			// who may write. A native upload of a member who may write parses
			// under slots of its own as well, so other forms of such members
			// never make it wait, and before its CSRF check it holds no upload
			// slot; its handler takes one after its write check.
			forms := formParses
			switch {
			case !id.CanWrite():
				forms = readerParses
			case fileUpload(r):
				forms = nativeUploadParses
			}
			// The CSV import serves only members who may write. Any other
			// member is refused before the body is read, and every import
			// body, whether its token comes inside it or in a header, is read
			// under an import slot, beyond the reach of stalled forms elsewhere.
			if csvImport(r) {
				if !id.CanWrite() {
					s.fail(w, r, store.ErrForbidden)
					return
				}
				if !waitParseSlot(r.Context(), importParses) {
					return
				}
				slot = importParses
			}
			token := r.Header.Get("X-CSRF-Token")
			// The archive upload sends its token as a header and streams its
			// body, which is never parsed as a form.
			if token == "" && !strings.Contains(r.Header.Get("Content-Type"), "application/json") && !archiveUpload(r) {
				// A native form sends its token inside the multipart body. The
				// parsed body stays in memory or temporary files until the
				// handler returns, so it waits for a slot of its kind first,
				// unless it holds an import slot; an upload handler takes an
				// upload slot of its own after its write check.
				if multipartForm(r) && slot == nil {
					if !waitParseSlot(r.Context(), forms) {
						return
					}
					slot = forms
				}
				if err = r.ParseMultipartForm(2 << 20); err != nil && r.MultipartForm == nil {
					if err = r.ParseForm(); err != nil {
						s.fail(w, r, store.Invalid{Message: "ungültiges Formular"})
						return
					}
				}
				token = r.FormValue("csrf")
			}
			if !s.Auth.ValidCSRF(cookie.Value, "session", token) {
				metrics.Default.Inc("household_csrf_rejections_total")
				s.fail(w, r, store.ErrForbidden)
				return
			}
			// The handler parses a multipart body whose token came in a
			// header on its first form access, so the body waits for a form
			// slot here, unless its handler takes a parse slot of its own
			// after its write check.
			if slot == nil && r.MultipartForm == nil && multipartForm(r) && !ownParseSlot(r) {
				if !waitParseSlot(r.Context(), forms) {
					return
				}
				slot = forms
			}
		}
		next(w, r)
	})
}

func (s *Server) authRequired(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeJSON(w, 401, map[string]string{"error": i18n.Text(requestLocale(r), "Anmeldung erforderlich")})
		return
	}
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}
func (s *Server) page(r *http.Request, title string) Page {
	nonce, _ := r.Context().Value(nonceKey).(string)
	csrf, _ := r.Context().Value(csrfKey).(string)
	return Page{Title: title, Locale: requestLocale(r), LanguageTag: i18n.LanguageTag(requestLocale(r)), ReturnTo: languageReturn(r.URL.RequestURI()), User: identity(r), CSRF: csrf, Nonce: nonce, Asset: s.assets, Modules: orderedModules(s.Store.Modules, requestModuleOrder(r)), States: s.Store.States(), Records: []store.Record{}, References: map[string][]store.Record{}, Key: value.UUID()}
}
func (s *Server) render(w http.ResponseWriter, r *http.Request, p Page) {
	p.Workspace = workspaceNavigation(r, p)
	// During a forced password change every other page redirects back, so
	// the notice and its link to the security settings wait until after it.
	if p.User.UserID != "" && !p.OfflineShell && !p.User.MustChange {
		p.MFANotice = s.mfaNotice(r, p.User)
	}
	p.Locale, p.LanguageTag = requestLocale(r), i18n.LanguageTag(requestLocale(r))
	p.Title, p.Error, p.Success = i18n.Text(p.Locale, p.Title), s.localizedError(p.Locale, p.Error), i18n.Message(p.Locale, p.Success)
	p.Modules, p.Module, p.Entity = localizedModules(p.Locale, p.Modules), localizedModule(p.Locale, p.Module), localizedEntity(p.Locale, p.Entity)
	p.Related = append([]Related(nil), p.Related...)
	for index := range p.Related {
		p.Related[index].Entity = localizedEntity(p.Locale, p.Related[index].Entity)
	}
	selected := s.templates
	if p.Locale == "en" && s.templatesEN != nil {
		selected = s.templatesEN
	}
	w.Header().Set("Content-Language", p.LanguageTag)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := selected.ExecuteTemplate(w, "page", p); err != nil {
		s.Log.Error("render response", "request_id", trace(r), "error", err)
	}
}

// rollbackRequest ends a request transaction after its handler, also after
// the client disconnected. It gives up after three seconds; pgx then closes
// the connection instead of returning it, so a stalled connection cannot
// keep the handler waiting.
func rollbackRequest(r *http.Request, tx pgx.Tx) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 3*time.Second)
	defer cancel()
	_ = tx.Rollback(ctx)
}

// acceptsJSON reports whether Accept headers name application/json, also
// with parameters, at a quality above zero: "q=0" means not acceptable.
func acceptsJSON(headers []string) bool {
	for _, header := range headers {
		for _, item := range mediaRanges(header) {
			media, params, err := mime.ParseMediaType(strings.TrimSpace(item))
			if err != nil || media != "application/json" {
				continue
			}
			q, set := params["q"]
			if !set {
				return true
			}
			if quality, err := strconv.ParseFloat(q, 64); err == nil && quality > 0 {
				return true
			}
		}
	}
	return false
}

// mediaRanges splits an Accept header at the commas between its media ranges,
// not at commas inside quoted parameter values such as profile="a,b".
func mediaRanges(header string) []string {
	var ranges []string
	start, quoted, escaped := 0, false, false
	for i, r := range header {
		switch {
		case escaped:
			escaped = false
		case quoted && r == '\\':
			escaped = true
		case r == '"':
			quoted = !quoted
		case r == ',' && !quoted:
			ranges = append(ranges, header[start:i])
			start = i + 1
		}
	}
	return append(ranges, header[start:])
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	status, message := 500, "Vorgang fehlgeschlagen; bitte erneut versuchen"
	var invalid store.Invalid
	var rejection auth.Rejection
	var pgerr *pgconn.PgError
	switch {
	case errors.Is(err, auth.ErrRecent):
		status, message = http.StatusUnprocessableEntity, auth.ErrRecent.Error()
	case errors.Is(err, auth.ErrSession):
		status, message = http.StatusUnauthorized, "Anmeldung erforderlich"
	case errors.As(err, &invalid):
		status, message = 422, invalid.Message
	case errors.As(err, &rejection):
		status, message = 422, string(rejection)
	case errors.Is(err, store.ErrNotFound):
		status, message = 404, "Nicht gefunden"
	case errors.Is(err, store.ErrConflict):
		status, message = 409, store.ErrConflict.Error()
	case errors.As(err, &pgerr) && (pgerr.Code == "55P03" || pgerr.Code == "40P01"):
		status, message = 409, "Gleichzeitige Änderung; bitte aktuelle Werte laden und prüfen"
	case errors.Is(err, store.ErrForbidden):
		status, message = 403, "Keine Berechtigung"
	case errors.Is(err, store.ErrMaintenanceBusy):
		status, message = 503, "Sicherung oder Wartung läuft gerade; bitte in einigen Sekunden erneut versuchen"
		w.Header().Set("Retry-After", "5")
	case errors.Is(err, store.ErrBusy):
		status, message = 503, "Module werden gerade verwendet; bitte in einigen Sekunden erneut versuchen"
		w.Header().Set("Retry-After", "5")
	case errors.Is(err, errFuelContract):
		// A failed contract inspection is retried within a minute.
		status, message = http.StatusServiceUnavailable, "Fahrzeugmodul vorübergehend nicht verfügbar: Datenbankvertrag wird geprüft."
		w.Header().Set("Retry-After", "60")
		w.Header().Set("Cache-Control", "private, no-store")
	case errors.Is(err, auth.ErrLimited):
		status, message = 429, auth.ErrLimited.Error()
		// Keep a shorter interval a caller already chose (for example uploads).
		if w.Header().Get("Retry-After") == "" {
			w.Header().Set("Retry-After", "900")
		}
	case errors.Is(err, auth.ErrCredentials):
		status, message = 401, auth.ErrCredentials.Error()
	case errors.As(err, &pgerr) && (pgerr.Code == "22021" || pgerr.Code == "22P05"):
		// PostgreSQL refuses NUL and invalid UTF-8 in text (22021) and \u0000 in
		// jsonb (22P05). The request is correctable; nothing was stored.
		status, message = http.StatusUnprocessableEntity, "Eingabe enthält ungültige Zeichen"
	case errors.As(err, &pgerr) && (pgerr.Code == "23503" || pgerr.Code == "23505" || pgerr.Code == "23514" || pgerr.Code == "23502" || pgerr.Code == "22003" || pgerr.Code == "22P02"):
		status, message = 409, "Daten widersprechen bestehenden Einträgen oder einer Integritätsregel"
	}
	if status == 500 {
		s.Log.Error("request failed", "request_id", trace(r), "error", err)
	}
	if strings.HasPrefix(r.URL.Path, "/api/") || acceptsJSON(r.Header.Values("Accept")) {
		body := map[string]string{"error": s.localizedError(requestLocale(r), message), "request_id": trace(r)}
		if errors.Is(err, auth.ErrRecent) {
			body["code"] = "reauth_required"
		}
		writeJSON(w, status, body)
		return
	}
	if status == http.StatusNotFound && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		// A missing page or record refused no input: say that nothing is
		// there and lead back to its module and the household start.
		p := s.page(r, "Nicht gefunden")
		p.View = "not-found"
		p.Extra = notFoundModule(r.URL.Path)
		s.renderStatus(w, r, p, status)
		return
	}
	p := s.page(r, "Vorgang prüfen")
	p.View = "error"
	p.Error = message
	s.renderStatus(w, r, p, status)
}

// renderStatus renders a page with a status other than 200. The headers
// render sets would come after WriteHeader and be dropped, so they are set
// first here.
func (s *Server) renderStatus(w http.ResponseWriter, r *http.Request, p Page, status int) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Language", i18n.LanguageTag(requestLocale(r)))
	w.WriteHeader(status)
	s.render(w, r, p)
}
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func readJSON(w http.ResponseWriter, r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return store.Invalid{Message: "ungültige JSON-Daten"}
	}
	var tail any
	if err := d.Decode(&tail); !errors.Is(err, io.EOF) {
		return store.Invalid{Message: "mehrere oder ungültige JSON-Dokumente nicht erlaubt"}
	}
	return nil
}
func formatMoney(v any) string {
	n := store.Int(v)
	sign := ""
	if n < 0 {
		sign = "−"
		n = -n
	}
	return fmt.Sprintf("%s%d,%02d €", sign, n/100, n%100)
}

// formatMoneyIn formats an amount in minor units in the page language. German
// keeps formatMoney; English matches HouseholdI18n.moneyExact in the browser,
// "€1,234.56" and "-€0.05".
func formatMoneyIn(locale string, v any) string {
	if locale != "en" {
		return formatMoney(v)
	}
	n := store.Int(v)
	sign := ""
	if n < 0 {
		sign = "-"
	}
	// Division truncates toward zero, so neither part overflows, not even
	// for the smallest int64.
	whole, cents := strings.TrimPrefix(strconv.FormatInt(n/100, 10), "-"), n%100
	if cents < 0 {
		cents = -cents
	}
	var grouped strings.Builder
	for i, digit := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			grouped.WriteByte(',')
		}
		grouped.WriteRune(digit)
	}
	return fmt.Sprintf("%s€%s.%02d", sign, grouped.String(), cents)
}
func formValue(f module.Field, v any) string {
	if v == nil {
		return f.Default
	}
	if f.Kind == "money" {
		if raw, ok := v.(string); ok && (strings.Contains(raw, ",") || strings.Contains(raw, ".")) {
			return raw
		}
		n := store.Int(v)
		sign := ""
		if n < 0 {
			sign = "-"
		}
		n = abs(n)
		return sign + strconv.FormatInt(n/100, 10) + "," + fmt.Sprintf("%02d", n%100)
	}
	return store.String(v)
}

func formatChoice(v any) string {
	raw := store.String(v)
	if raw == "user" {
		return "Eigene Angabe"
	}
	if raw == "manufacturer" {
		return "Herstellerangabe"
	}
	if raw == "" {
		return "Keine Angabe"
	}
	labels := map[string]string{"piece": "Stück", "portion": "Portionen", "tsp": "TL", "tbsp": "EL", "available": "Verfügbar", "unavailable": "Nicht verfügbar", "substituted": "Ersatz gewählt", "diesel": "Diesel", "petrol": "Benzin", "lpg": "LPG", "cng": "CNG", "receive": "Zugang", "consume": "Verbrauch", "waste": "Entsorgung", "adjust": "Korrektur", "expense": "Ausgabe", "refund": "Erstattung", "dinner": "Abendessen", "lunch": "Mittagessen", "breakfast": "Frühstück", "snack": "Zwischenmahlzeit", "actual": "Abgelesen", "estimated": "Geschätzt"}
	if label, ok := labels[raw]; ok {
		return label
	}
	return raw
}
func abs(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}
func dict(values ...any) map[string]any {
	m := map[string]any{}
	for i := 0; i+1 < len(values); i += 2 {
		m[fmt.Sprint(values[i])] = values[i+1]
	}
	return m
}

func formatQuantity(v any) string {
	raw := store.String(v)
	r, err := value.Decimal(raw)
	if err != nil {
		return raw
	}
	return strings.ReplaceAll(strings.TrimRight(strings.TrimRight(r.FloatString(6), "0"), "."), ".", ",")
}
