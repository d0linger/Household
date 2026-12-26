package store

import (
	"encoding/json"
	"errors"
	"testing"
)

func energyRaw(data Record) map[string]json.RawMessage {
	result := map[string]json.RawMessage{}
	for field, value := range data {
		raw, err := json.Marshal(value)
		if err != nil {
			panic(err)
		}
		result[field] = raw
	}
	return result
}

func TestEnergyCommandsRequireExactTypedRegisterVersion(t *testing.T) {
	base := Record{"register_id": "00000000-0000-4000-8000-000000000001", "register_version": "1", "device_id": "00000000-0000-4000-8000-000000000002", "measured_at": "2026-01-01T00:00:00Z", "value": "1.000001", "kind": "actual"}
	for _, tc := range []struct {
		name, field   string
		value         any
		remove, valid bool
	}{
		{"valid", "value", "1.000001", false, true}, {"missing register version", "register_version", nil, true, false},
		{"stale-shaped version", "register_version", "01", false, false}, {"numeric lossy value", "value", 1.1, false, false},
		{"negative", "value", "-1", false, false}, {"unknown field", "sql", "SELECT", false, false},
		{"wrong measurement quality", "kind", "calculated", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := Record{}
			for k, v := range base {
				data[k] = v
			}
			if tc.remove {
				delete(data, tc.field)
			} else {
				data[tc.field] = tc.value
			}
			_, err := energyNormalize(EnergyCommand{Action: "reading.save", Generation: 1, Data: energyRaw(data)})
			if (err == nil) != tc.valid {
				t.Fatal(err)
			}
		})
	}
}

func TestEnergyBillAmountFitsFinanceEntry(t *testing.T) {
	register := Record{"register_id": "00000000-0000-4000-8000-000000000001", "register_version": "1"}
	for _, tc := range []struct {
		name, action, amount, message string
	}{
		{"largest bill", "bill.save", "1000000000000", ""},
		{"bill above the Finance bound", "bill.save", "1000000000001", "Rechnungsbetrag höchstens 10 Milliarden Euro angeben"},
		{"payment keeps the wider bound", "payment.save", "1000000000001", ""},
		{"payment above its bound", "payment.save", "9000000000000001", "Positiven Betrag als ganze Centzahl angeben"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := Record{"amount_minor": tc.amount}
			for k, v := range register {
				data[k] = v
			}
			if tc.action == "bill.save" {
				data["occurred_on"], data["title"], data["kind"] = "2026-10-30", "Jahresabrechnung", "invoice"
			} else {
				data["paid_on"] = "2026-10-30"
			}
			_, err := energyNormalize(EnergyCommand{Action: tc.action, Generation: 1, Data: energyRaw(data)})
			var invalid Invalid
			if tc.message == "" && err != nil || tc.message != "" && (!errors.As(err, &invalid) || invalid.Message != tc.message) {
				t.Fatalf("energyNormalize(%s, %s) = %v; want %q", tc.action, tc.amount, err, tc.message)
			}
		})
	}
}
