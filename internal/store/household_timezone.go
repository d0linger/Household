package store

import (
	"context"
	"fmt"
	"time"
)

// HouseholdTimezone returns the household IANA time zone in which generic date-time
// fields are shown and read as wall-clock values.
func (s *Store) HouseholdTimezone(ctx context.Context, householdID string) (string, error) {
	var zone string
	if err := s.Pool.QueryRow(ctx, "SELECT timezone FROM core.households WHERE id=$1", householdID).Scan(&zone); err != nil {
		return "", fmt.Errorf("read household time zone: %w", err)
	}
	// LoadLocation accepts "" and "Local" as server-dependent aliases; a browser cannot resolve either.
	if _, err := time.LoadLocation(zone); err != nil || zone == "" || zone == "Local" {
		return "", fmt.Errorf("household time zone %q is not an IANA zone", zone)
	}
	return zone, nil
}
