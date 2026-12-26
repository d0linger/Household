package web

import (
	"net/http/httptest"
	"testing"

	"household/internal/module"
)

func TestEntityTimezoneSkipsEntitiesWithoutDateTimeFields(t *testing.T) {
	t.Parallel()
	// A nil Store proves that no household lookup happens for such entities.
	zone, err := (&Server{}).entityTimezone(httptest.NewRequest("GET", "/m/meters/meters", nil), module.Entity{Fields: []module.Field{module.Text("name", "Name", true), module.Date("installed_on", "Eingebaut am", true)}})
	if zone != "" || err != nil {
		t.Fatalf("entityTimezone = %q, %v; want no zone and no lookup", zone, err)
	}
}
