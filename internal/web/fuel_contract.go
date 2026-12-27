package web

import (
	"errors"
	"net/http"
)

// errFuelContract refuses Fuel work while the database contract is not known
// to hold. fail answers it with 503: the condition belongs to the instance and
// passes, it is no decision about the member's permissions.
var errFuelContract = errors.New("datenbankvertrag für fahrzeuge nicht bestätigt")

// fuelContract refuses a Fuel route while contractsPassed is false: before the
// first background contract inspection passed, after a failed one, after a
// live restore until the restored database passed one, and when the last pass
// is older than contractMaxAge. Fuel requests do not evaluate fuel.module_ready() themselves,
// which inspects the catalog for about a second; the published verdict costs
// two atomic loads. It runs inside require, so authentication, CSRF and the
// locale behave as on every route, and before the handler reads or writes any
// Fuel data.
func (s *Server) fuelContract(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.contractsPassed() {
			s.fail(w, r, errFuelContract)
			return
		}
		next(w, r)
	}
}

// moduleContract applies fuelContract to a generic module route whose module
// is Fuel. Module activation and purge requests stay open, so an administrator
// can still deactivate Fuel while its contract fails.
func (s *Server) moduleContract(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("module") == "fuel" && !s.contractsPassed() {
			s.fail(w, r, errFuelContract)
			return
		}
		next(w, r)
	}
}

// ContractsPassed reports the verdict fuelContract follows, so the background
// worker can hold back Fuel work on the same terms.
func (s *Server) ContractsPassed() bool { return s.contractsPassed() }
