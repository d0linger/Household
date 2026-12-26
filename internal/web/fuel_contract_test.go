package web

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// fuelContractCall sends one API request for module through wrap and reports
// whether the wrapped handler ran.
func fuelContractCall(t *testing.T, wrap func(http.HandlerFunc) http.HandlerFunc, module, locale string) (*httptest.ResponseRecorder, bool) {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, "http://localhost:8100/api/v1/m/"+module+"/vehicles", nil)
	request.SetPathValue("module", module)
	if locale != "" {
		request.AddCookie(&http.Cookie{Name: "household_locale", Value: locale})
	}
	response := httptest.NewRecorder()
	ran := false
	wrap(func(w http.ResponseWriter, _ *http.Request) {
		ran = true
		w.WriteHeader(http.StatusOK)
	})(response, request)
	return response, ran
}

// fuelContractRefusedJSON checks the complete refusal of a Fuel API request.
func fuelContractRefusedJSON(t *testing.T, response *httptest.ResponseRecorder, ran bool, message string) {
	t.Helper()
	if ran {
		t.Error("the Fuel handler ran without a current contract pass")
	}
	var body struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Errorf("refusal is no JSON error: %v %q", err, response.Body.String())
	}
	if response.Code != http.StatusServiceUnavailable || response.Header().Get("Retry-After") != "60" ||
		response.Header().Get("Cache-Control") != "private, no-store" || body.Error != message {
		t.Errorf("refusal = %d Retry-After %q Cache-Control %q error %q, want 503, 60, private, no-store and %q",
			response.Code, response.Header().Get("Retry-After"), response.Header().Get("Cache-Control"), body.Error, message)
	}
}

func TestFuelContractRefusesFuelRequestsWithoutACurrentPass(t *testing.T) {
	t.Parallel()
	const german = "Fahrzeugmodul vorübergehend nicht verfügbar: Datenbankvertrag wird geprüft."
	const english = "The vehicle module is temporarily unavailable: the database contract is being checked."
	now := time.Now()
	for _, tc := range []struct {
		name    string
		verdict *contractVerdict
		restore bool
		open    bool
	}{
		{"current pass", &contractVerdict{passed: true, at: now}, false, true},
		{"no completed inspection", nil, false, false},
		{"failed inspection", &contractVerdict{at: now}, false, false},
		{"pass older than the maximum age", &contractVerdict{passed: true, at: now.Add(-contractMaxAge)}, false, false},
		{"pass from before a live restore", &contractVerdict{passed: true, at: now}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := &Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
			if tc.verdict != nil {
				s.readiness.verdict.Store(tc.verdict)
			}
			if tc.restore {
				// The restore may have replaced the database the verdict describes.
				s.startPause("SYNTHETIC restore")
				s.endPause()
			}
			if s.ContractsPassed() != tc.open {
				t.Errorf("ContractsPassed = %v, want %v", s.ContractsPassed(), tc.open)
			}
			for name, wrap := range map[string]func(http.HandlerFunc) http.HandlerFunc{"Fuel route": s.fuelContract, "generic Fuel route": s.moduleContract} {
				response, ran := fuelContractCall(t, wrap, "fuel", "")
				if tc.open {
					if !ran || response.Code != http.StatusOK {
						t.Errorf("%s: a current pass must serve Fuel, got %d (handler ran: %v)", name, response.Code, ran)
					}
					continue
				}
				fuelContractRefusedJSON(t, response, ran, german)
				response, ran = fuelContractCall(t, wrap, "fuel", "en")
				fuelContractRefusedJSON(t, response, ran, english)
			}
			// Other modules do not depend on the Fuel verdict.
			if response, ran := fuelContractCall(t, s.moduleContract, "pantry", ""); !ran || response.Code != http.StatusOK {
				t.Errorf("a generic Pantry route was refused: %d", response.Code)
			}
		})
	}
}
