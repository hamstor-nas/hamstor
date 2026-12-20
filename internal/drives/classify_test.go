// SPDX-License-Identifier: AGPL-3.0-only

package drives

import (
	"encoding/json"
	"testing"
)

func smartFrom(t *testing.T, js string) *smartJSON {
	t.Helper()
	var s smartJSON
	if err := json.Unmarshal([]byte(js), &s); err != nil {
		t.Fatal(err)
	}
	return &s
}

func ip(v int) *int { return &v }

func TestTemperatureLimits(t *testing.T) {
	none := `{"smart_status":{"passed":true}}`
	own := `{"smart_status":{"passed":true},"temperature":{"current":60,"op_limit_max":65,"critical_limit_max":75}}`
	for _, c := range []struct {
		typ, js string
		temp    *int
		want    string
	}{
		{TypeHDD, none, ip(44), HealthOK},
		{TypeHDD, none, ip(45), HealthWarning},
		{TypeHDD, none, ip(55), HealthCritical},
		{TypeSSD, none, ip(59), HealthOK},
		{TypeSSD, none, ip(60), HealthWarning},
		{TypeSSD, none, ip(70), HealthCritical},
		{TypeNVMe, none, ip(69), HealthOK},
		{TypeNVMe, none, ip(70), HealthWarning},
		{TypeNVMe, none, ip(80), HealthCritical},
		// NVMe prefers its own WCTEMP/CCTEMP.
		{TypeNVMe, own, ip(64), HealthOK},
		{TypeNVMe, own, ip(65), HealthWarning},
		{TypeNVMe, own, ip(75), HealthCritical},
		// Low and implausible values never change the state.
		{TypeSSD, none, ip(8), HealthOK},
		{TypeHDD, none, ip(-5), HealthOK},
		{TypeHDD, none, ip(200), HealthOK},
		{TypeUnknown, none, ip(90), HealthOK},
		{TypeHDD, none, nil, HealthOK},
	} {
		if got := classify(c.typ, smartFrom(t, c.js), c.temp).State; got != c.want {
			t.Errorf("%s %v °C: %s, want %s", c.typ, deref2(c.temp), got, c.want)
		}
	}
}

func deref2(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

func TestNVMeRules(t *testing.T) {
	for js, want := range map[string]string{
		`{"nvme_smart_health_information_log":{"critical_warning":0,"media_errors":0,"percentage_used":1,"available_spare":100,"available_spare_threshold":10,"num_err_log_entries":99999}}`: HealthOK,
		`{"nvme_smart_health_information_log":{"critical_warning":4}}`:                                HealthCritical,
		`{"nvme_smart_health_information_log":{"media_errors":1}}`:                                    HealthWarning,
		`{"nvme_smart_health_information_log":{"percentage_used":90}}`:                                HealthWarning,
		`{"nvme_smart_health_information_log":{"percentage_used":100}}`:                               HealthCritical,
		`{"nvme_smart_health_information_log":{"available_spare":10,"available_spare_threshold":10}}`: HealthCritical,
		`{"nvme_smart_health_information_log":{"available_spare":11,"available_spare_threshold":10}}`: HealthOK,
		`{"nvme_smart_health_information_log":{"available_spare":0,"available_spare_threshold":0}}`:   HealthOK,
	} {
		if got := classify(TypeNVMe, smartFrom(t, js), nil).State; got != want {
			t.Errorf("%s: %s, want %s", js, got, want)
		}
	}
}

func TestATARules(t *testing.T) {
	attr := func(id int, raw int, when string) string {
		b, _ := json.Marshal(map[string]any{"ata_smart_attributes": map[string]any{"table": []any{
			map[string]any{"id": id, "name": "X", "when_failed": when, "raw": map[string]any{"value": raw, "string": "packed"}}}}})
		return string(b)
	}
	for _, c := range []struct {
		js, want string
	}{
		{attr(5, 0, ""), HealthOK},
		{attr(5, 1, ""), HealthWarning},
		{attr(197, 3, ""), HealthWarning},
		{attr(198, 1, ""), HealthWarning},
		{attr(199, 7, ""), HealthWarning},
		{attr(194, 141733920776, ""), HealthOK}, // packed temperature raw is never a counter
		{attr(9, 50000, ""), HealthOK},          // power-on hours alone never change the state
		{attr(1, 0, "now"), HealthCritical},
		{attr(1, 0, "past"), HealthWarning},
		{`{"smart_status":{"passed":false}}`, HealthCritical},
		{`{"smart_status":{"passed":true}}`, HealthOK},
	} {
		if got := classify(TypeHDD, smartFrom(t, c.js), nil).State; got != c.want {
			t.Errorf("%s: %s, want %s", c.js, got, c.want)
		}
	}
}

func TestDriveTypePrecedence(t *testing.T) {
	yes, no := true, false
	for _, c := range []struct {
		dk   disk
		js   string
		want string
	}{
		{disk{Name: "sda", Rota: &yes}, `{"device":{"protocol":"ATA"},"rotation_rate":0}`, TypeSSD}, // smartctl wins over lsblk
		// SCSI: smartctl's JSON reports 0 also when the rate is not reported
		// (QEMU disk on the Claude development VM, kernel rotational=1): lsblk decides.
		{disk{Name: "sda", Rota: &yes}, `{"device":{"protocol":"SCSI"},"rotation_rate":0}`, TypeHDD},
		{disk{Name: "sda", Rota: &no}, `{"device":{"protocol":"SCSI"},"rotation_rate":0}`, TypeSSD},
		{disk{Name: "sda", Rota: &no}, `{"device":{"protocol":"SCSI"},"rotation_rate":7200}`, TypeHDD},
		{disk{Name: "sda", Rota: &no}, `{"rotation_rate":7200}`, TypeHDD},
		{disk{Name: "sda", Rota: &yes}, `{}`, TypeHDD}, // lsblk fallback
		{disk{Name: "sda", Rota: &no}, `{}`, TypeSSD},
		{disk{Name: "sda"}, `{}`, TypeUnknown},
		{disk{Name: "nvme0n1", Tran: "nvme"}, `{"rotation_rate":0}`, TypeNVMe},
		{disk{Name: "sdb"}, `{"device":{"protocol":"NVMe"}}`, TypeNVMe},
	} {
		if got := driveType(c.dk, smartFrom(t, c.js)); got != c.want {
			t.Errorf("%+v %s: %s, want %s", c.dk, c.js, got, c.want)
		}
	}
	if got := driveType(disk{Name: "vda", Rota: &yes}, nil); got != TypeHDD {
		t.Errorf("without smartctl data: %s", got)
	}
}
