// SPDX-License-Identifier: AGPL-3.0-only

package notify

import (
	"strings"
	"testing"

	"github.com/hamstor-nas/hamstor/internal/drives"
)

// TestSubjects lists every subject about a single alert. The alerts carry
// everything that must stay out of a subject.
func TestSubjects(t *testing.T) {
	r := func(code string, params ...string) Reason {
		p := map[string]string{}
		for i := 0; i < len(params); i += 2 {
			p[params[i]] = params[i+1]
		}
		return Reason{Code: code, Params: p}
	}
	const warning, critical = SeverityWarning, SeverityCritical
	deviceErrors := r("device_errors", "read", "0", "write", "2", "checksum", "5")
	held := r("snapshot_held", "snapshot", "tank/a@secret-name")
	for _, c := range []struct {
		kind, typ, severity string
		reasons             []Reason
		en, de              string
	}{
		{KindRaised, TypePoolState, warning, []Reason{r("pool_state", "state", "DEGRADED")}, "Warning: Pool tank is DEGRADED", "Warnung: Pool tank ist DEGRADED"},
		{KindWorsened, TypePoolState, critical, []Reason{r("pool_state", "state", "FAULTED")}, "Critical: Pool tank is FAULTED", "Kritisch: Pool tank ist FAULTED"},
		{KindReminder, TypePoolState, warning, []Reason{r("pool_state", "state", "DEGRADED")}, "Reminder: Warning: Pool tank is DEGRADED", "Erinnerung: Warnung: Pool tank ist DEGRADED"},
		{KindCleared, TypePoolState, warning, []Reason{r("pool_state", "state", "DEGRADED")}, "Resolved: Pool tank is ONLINE again", "Behoben: Pool tank ist wieder ONLINE"},
		{KindGone, TypePoolState, warning, []Reason{r("pool_state", "state", "DEGRADED")}, "No longer present: Pool tank (was DEGRADED)", "Nicht mehr vorhanden: Pool tank (war DEGRADED)"},

		{KindRaised, TypePoolErrors, warning, []Reason{deviceErrors}, "Warning: Pool tank has device errors", "Warnung: Pool tank hat Gerätefehler"},
		{KindRaised, TypePoolErrors, critical, []Reason{r("data_errors", "count", "3")}, "Critical: Pool tank has 3 data errors", "Kritisch: Pool tank hat 3 Datenfehler"},
		{KindRaised, TypePoolErrors, critical, []Reason{r("data_errors", "count", "1")}, "Critical: Pool tank has 1 data error", "Kritisch: Pool tank hat 1 Datenfehler"},
		{KindRaised, TypePoolErrors, critical, []Reason{deviceErrors, r("data_errors", "count", "3")}, "Critical: Pool tank has device errors and data errors", "Kritisch: Pool tank hat Geräte- und Datenfehler"},
		{KindCleared, TypePoolErrors, warning, []Reason{deviceErrors}, "Resolved: Pool tank has no errors any more", "Behoben: Pool tank hat keine Fehler mehr"},
		{KindGone, TypePoolErrors, warning, []Reason{deviceErrors}, "No longer present: Pool tank (had errors)", "Nicht mehr vorhanden: Pool tank (hatte Fehler)"},

		{KindRaised, TypeDriveHealth, critical, []Reason{r(drives.ReasonSmartFailed)}, "Critical: S.M.A.R.T. assessment of drive sda is FAILED", "Kritisch: S.M.A.R.T.-Bewertung von Laufwerk sda ist FEHLGESCHLAGEN"},
		{KindRaised, TypeDriveHealth, critical, []Reason{r(drives.ReasonAttributeFailing, "attribute", "Spin_Up_Time")}, "Critical: S.M.A.R.T. attribute Spin_Up_Time of drive sda has reached its threshold", "Kritisch: S.M.A.R.T.-Attribut Spin_Up_Time von Laufwerk sda hat seine Schwelle erreicht"},
		{KindRaised, TypeDriveHealth, warning, []Reason{r(drives.ReasonAttributeFailedPast, "attribute", "Spin_Up_Time")}, "Warning: S.M.A.R.T. attribute Spin_Up_Time of drive sda reached its threshold in the past", "Warnung: S.M.A.R.T.-Attribut Spin_Up_Time von Laufwerk sda hatte früher seine Schwelle erreicht"},
		{KindRaised, TypeDriveHealth, warning, []Reason{r(drives.ReasonReallocated, "value", "8")}, "Warning: Drive sda has 8 reallocated sectors", "Warnung: Laufwerk sda hat 8 umgelagerte Sektoren"},
		{KindRaised, TypeDriveHealth, warning, []Reason{r(drives.ReasonReallocated, "value", "1")}, "Warning: Drive sda has 1 reallocated sector", "Warnung: Laufwerk sda hat 1 umgelagerten Sektor"},
		{KindRaised, TypeDriveHealth, warning, []Reason{r(drives.ReasonPending, "value", "8")}, "Warning: Drive sda has 8 sectors pending reallocation", "Warnung: Laufwerk sda hat 8 Sektoren, die auf Umlagerung warten"},
		{KindRaised, TypeDriveHealth, warning, []Reason{r(drives.ReasonPending, "value", "1")}, "Warning: Drive sda has 1 sector pending reallocation", "Warnung: Laufwerk sda hat 1 Sektor, der auf Umlagerung wartet"},
		{KindRaised, TypeDriveHealth, warning, []Reason{r(drives.ReasonOfflineUncorrectable, "value", "8")}, "Warning: Drive sda has 8 uncorrectable sectors", "Warnung: Laufwerk sda hat 8 nicht korrigierbare Sektoren"},
		{KindRaised, TypeDriveHealth, warning, []Reason{r(drives.ReasonOfflineUncorrectable, "value", "1")}, "Warning: Drive sda has 1 uncorrectable sector", "Warnung: Laufwerk sda hat 1 nicht korrigierbaren Sektor"},
		{KindRaised, TypeDriveHealth, warning, []Reason{r(drives.ReasonCRCErrors, "value", "8")}, "Warning: Drive sda has 8 interface CRC errors", "Warnung: Laufwerk sda hat 8 CRC-Fehler der Schnittstelle"},
		{KindRaised, TypeDriveHealth, warning, []Reason{r(drives.ReasonCRCErrors, "value", "1")}, "Warning: Drive sda has 1 interface CRC error", "Warnung: Laufwerk sda hat 1 CRC-Fehler der Schnittstelle"},
		{KindRaised, TypeDriveHealth, critical, []Reason{r(drives.ReasonNVMeCriticalWarning, "value", "4")}, "Critical: Drive sda reports a critical NVMe warning", "Kritisch: Laufwerk sda meldet eine kritische NVMe-Warnung"},
		{KindRaised, TypeDriveHealth, warning, []Reason{r(drives.ReasonNVMeMediaErrors, "value", "8")}, "Warning: Drive sda has 8 media errors", "Warnung: Laufwerk sda hat 8 Medienfehler"},
		{KindRaised, TypeDriveHealth, warning, []Reason{r(drives.ReasonNVMeMediaErrors, "value", "1")}, "Warning: Drive sda has 1 media error", "Warnung: Laufwerk sda hat 1 Medienfehler"},
		{KindRaised, TypeDriveHealth, warning, []Reason{r(drives.ReasonNVMeWearHigh, "value", "92", "limit", "90")}, "Warning: Drive sda has used 92 % of its rated endurance", "Warnung: Laufwerk sda hat 92 % seiner Nenn-Lebensdauer verbraucht"},
		{KindRaised, TypeDriveHealth, warning, []Reason{r(drives.ReasonNVMeSpareLow, "value", "5", "limit", "10")}, "Warning: Drive sda has only 5 % available spare left", "Warnung: Laufwerk sda hat nur noch 5 % verfügbare Reserve"},
		{KindRaised, TypeDriveHealth, critical, []Reason{r(drives.ReasonSmartFailed), r(drives.ReasonReallocated, "value", "8")}, "Critical: Drive sda has 2 S.M.A.R.T. problems", "Kritisch: Laufwerk sda hat 2 S.M.A.R.T.-Probleme"},
		{KindCleared, TypeDriveHealth, warning, []Reason{r(drives.ReasonPending, "value", "8")}, "Resolved: S.M.A.R.T. health of drive sda is OK again", "Behoben: S.M.A.R.T.-Zustand von Laufwerk sda ist wieder OK"},
		{KindGone, TypeDriveHealth, warning, []Reason{r(drives.ReasonPending, "value", "8")}, "No longer present: Drive sda (had S.M.A.R.T. problems)", "Nicht mehr vorhanden: Laufwerk sda (hatte S.M.A.R.T.-Probleme)"},

		{KindRaised, TypeDriveTemp, warning, []Reason{r(drives.ReasonTemperature, "value", "52", "limit", "50")}, "Warning: Drive sda is too hot: 52 °C", "Warnung: Laufwerk sda ist zu warm: 52 °C"},
		{KindCleared, TypeDriveTemp, warning, []Reason{r(drives.ReasonTemperature, "value", "52", "limit", "50")}, "Resolved: Drive sda is no longer too hot", "Behoben: Laufwerk sda ist nicht mehr zu warm"},
		{KindGone, TypeDriveTemp, warning, []Reason{r(drives.ReasonTemperature, "value", "52", "limit", "50")}, "No longer present: Drive sda (was too hot)", "Nicht mehr vorhanden: Laufwerk sda (war zu warm)"},

		{KindRaised, TypeDriveUnreadable, warning, []Reason{r("smart_" + drives.SmartStateError)}, "Warning: S.M.A.R.T. data of drive sda cannot be read", "Warnung: S.M.A.R.T.-Daten von Laufwerk sda sind nicht lesbar"},
		{KindCleared, TypeDriveUnreadable, warning, []Reason{r("smart_" + drives.SmartStateNoData)}, "Resolved: S.M.A.R.T. data of drive sda can be read again", "Behoben: S.M.A.R.T.-Daten von Laufwerk sda sind wieder lesbar"},
		{KindGone, TypeDriveUnreadable, warning, []Reason{r("smart_" + drives.SmartStateNoData)}, "No longer present: Drive sda (S.M.A.R.T. data was not readable)", "Nicht mehr vorhanden: Laufwerk sda (S.M.A.R.T.-Daten waren nicht lesbar)"},

		{KindRaised, TypeSnapshotMissing, warning, []Reason{r("snapshot_low_space", "free", "4")}, "Warning: Automatic snapshot of tank/a skipped: only 4 % of the pool is free", "Warnung: Automatischer Snapshot von tank/a übersprungen: nur 4 % des Pools frei"},
		{KindRaised, TypeSnapshotMissing, warning, []Reason{r("snapshot_pool_not_online", "state", "SUSPENDED")}, "Warning: Automatic snapshot of tank/a skipped: the pool is SUSPENDED", "Warnung: Automatischer Snapshot von tank/a übersprungen: Pool ist SUSPENDED"},
		{KindRaised, TypeSnapshotMissing, warning, []Reason{r("snapshot_pool_read_only")}, "Warning: Automatic snapshot of tank/a skipped: the pool is read-only", "Warnung: Automatischer Snapshot von tank/a übersprungen: Pool ist nur lesbar"},
		{KindRaised, TypeSnapshotMissing, warning, []Reason{r("snapshot_pool_missing")}, "Warning: Automatic snapshot of tank/a skipped: the pool is not imported", "Warnung: Automatischer Snapshot von tank/a übersprungen: Pool ist nicht importiert"},
		{KindRaised, TypeSnapshotMissing, warning, []Reason{r("snapshot_pool_busy")}, "Warning: Automatic snapshot of tank/a skipped: the pool is busy", "Warnung: Automatischer Snapshot von tank/a übersprungen: Pool ist beschäftigt"},
		{KindRaised, TypeSnapshotMissing, warning, []Reason{r("snapshot_zfs_unavailable")}, "Warning: Automatic snapshot of tank/a skipped: ZFS is not available", "Warnung: Automatischer Snapshot von tank/a übersprungen: ZFS ist nicht verfügbar"},
		{KindRaised, TypeSnapshotMissing, warning, []Reason{r("snapshot_failed", "message", "secret-message")}, "Warning: Automatic snapshot of tank/a failed", "Warnung: Automatischer Snapshot von tank/a fehlgeschlagen"},
		{KindCleared, TypeSnapshotMissing, warning, []Reason{r("snapshot_pool_busy")}, "Resolved: Automatic snapshots of tank/a work again", "Behoben: Automatische Snapshots von tank/a funktionieren wieder"},
		{KindGone, TypeSnapshotMissing, warning, []Reason{r("snapshot_pool_busy")}, "No longer present: Snapshot policy of tank/a (a snapshot was missing)", "Nicht mehr vorhanden: Snapshot-Richtlinie von tank/a (ein Snapshot fehlte)"},

		{KindRaised, TypeSnapshotRetention, warning, []Reason{held}, "Warning: Old automatic snapshots of tank/a cannot be deleted", "Warnung: Alte automatische Snapshots von tank/a lassen sich nicht löschen"},
		{KindCleared, TypeSnapshotRetention, warning, []Reason{held}, "Resolved: Deleting old automatic snapshots of tank/a works again", "Behoben: Löschen alter automatischer Snapshots von tank/a funktioniert wieder"},
		{KindGone, TypeSnapshotRetention, warning, []Reason{held}, "No longer present: Snapshot policy of tank/a (old snapshots could not be deleted)", "Nicht mehr vorhanden: Snapshot-Richtlinie von tank/a (alte Snapshots ließen sich nicht löschen)"},

		{KindRaised, TypeSnapshotOrphaned, warning, []Reason{r("snapshot_dataset_missing")}, "Warning: Dataset tank/a with a snapshot policy is missing", "Warnung: Dataset tank/a mit Snapshot-Richtlinie fehlt"},
		{KindCleared, TypeSnapshotOrphaned, warning, []Reason{r("snapshot_dataset_missing")}, "Resolved: Dataset tank/a is there again", "Behoben: Dataset tank/a ist wieder da"},
		{KindGone, TypeSnapshotOrphaned, warning, []Reason{r("snapshot_dataset_missing")}, "No longer present: Snapshot policy of tank/a (the dataset was missing)", "Nicht mehr vorhanden: Snapshot-Richtlinie von tank/a (das Dataset fehlte)"},
	} {
		object := "tank"
		switch {
		case strings.HasPrefix(c.typ, "drive_"):
			object = "sda"
		case strings.HasPrefix(c.typ, "snapshot_"):
			object = "tank/a"
		}
		m := outMail{Items: []item{{Kind: c.kind, Condition: condition{
			Alert:     Alert{Type: c.typ, Severity: c.severity, Object: object, Model: "secret-model", Reasons: c.reasons},
			SerialEnd: "secret-serial", Devices: []device{{Name: "secret-device", State: "FAULTED"}}}}}}
		for lang, want := range map[string]string{"en": c.en, "de": c.de} {
			got := translator(locales[lang]).subject(m, "nas")
			if got != "[hamstor nas] "+want {
				t.Errorf("%s %s %s:\n got %s\nwant %s", lang, c.kind, c.typ, got, want)
			}
			if strings.Contains(got, "secret") {
				t.Errorf("subject says too much: %s", got)
			}
		}
	}
}
