package store

import (
	"math/big"

	"household/internal/value"
)

// ReportHistoryLimit bounds chronological consumption calculations. Queries read
// one additional row so exceeding the bound cannot silently produce a partial report.
const ReportHistoryLimit = 10000

// FuelConsumption joins partial fills only between two full fills in one series.
// A missing fill resets the baseline. Different fuels never share a segment.
func FuelConsumption(rows []Record) []Record {
	type segment struct {
		baseline *big.Rat
		quantity *big.Rat
		fuel     string
		id       string
		date     string
	}
	series := map[string]*segment{}
	result := []Record{}
	for _, row := range rows {
		key := String(row["series"])
		reading, err := value.Decimal(String(row["odometer"]))
		if err != nil {
			continue
		}
		quantity, err := value.Decimal(String(row["quantity"]))
		if err != nil {
			continue
		}
		full, _ := row["full"].(bool)
		missing, _ := row["missing"].(bool)
		fuel := String(row["fuel_type"])
		state := series[key]
		if state == nil || missing || state.fuel != fuel {
			state = &segment{quantity: new(big.Rat), fuel: fuel}
			series[key] = state
		}
		if state.baseline != nil {
			state.quantity.Add(state.quantity, quantity)
		}
		if !full {
			continue
		}
		if state.baseline != nil {
			distance := new(big.Rat).Sub(reading, state.baseline)
			if distance.Sign() > 0 {
				consumption := new(big.Rat).Mul(new(big.Rat).Quo(state.quantity, distance), big.NewRat(100, 1))
				result = append(result, Record{"from": state.id, "to": row["id"], "from_date": state.date, "to_date": row["date"], "series": key, "vehicle": row["vehicle"], "vehicle_name": row["vehicle_name"], "series_label": row["series_label"], "date": row["date"], "distance": distance.FloatString(3), "quantity": state.quantity.FloatString(3), "per_100km": consumption.FloatString(2), "unit": map[string]string{"cng": "kg/100 km"}[fuel]})
				if fuel != "cng" {
					result[len(result)-1]["unit"] = "l/100 km"
				}
			}
		}
		state.baseline = new(big.Rat).Set(reading)
		state.quantity = new(big.Rat)
		state.id = String(row["id"])
		state.date = String(row["date"])
	}
	return result
}
