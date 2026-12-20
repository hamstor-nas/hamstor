// SPDX-License-Identifier: AGPL-3.0-only

package drives

import (
	"strings"
)

// Drive types.
const (
	TypeHDD     = "hdd"
	TypeSSD     = "ssd"
	TypeNVMe    = "nvme"
	TypeUnknown = "unknown"
)

// Temperature limits in °C per drive type (docs/REQUIREMENTS.md). NVMe
// drives that report their own limits (WCTEMP/CCTEMP) use those instead.
// Only high temperatures change the state; implausible values above
// maxPlausibleTemp are shown but ignored.
var tempLimits = map[string][2]int{
	TypeHDD:  {45, 55},
	TypeSSD:  {60, 70},
	TypeNVMe: {70, 80},
}

const maxPlausibleTemp = 150

// Reason codes (translated by the UI, documented in docs/DRIVES.md).
const (
	ReasonSmartFailed          = "smart_failed"
	ReasonAttributeFailing     = "attribute_failing"
	ReasonAttributeFailedPast  = "attribute_failed_past"
	ReasonReallocated          = "reallocated_sectors"
	ReasonPending              = "pending_sectors"
	ReasonOfflineUncorrectable = "offline_uncorrectable"
	ReasonCRCErrors            = "crc_errors"
	ReasonNVMeCriticalWarning  = "nvme_critical_warning"
	ReasonNVMeMediaErrors      = "nvme_media_errors"
	ReasonNVMeWearHigh         = "nvme_percentage_used"
	ReasonNVMeSpareLow         = "nvme_spare_low"
	ReasonTemperature          = "temperature_high"
)

// ATA attributes that raise a warning when their raw value is above 0.
var ataCounters = map[int]string{
	5:   ReasonReallocated,
	197: ReasonPending,
	198: ReasonOfflineUncorrectable,
	199: ReasonCRCErrors,
}

// driveType determines HDD/SSD/NVMe: NVMe from the protocol or transport,
// otherwise smartctl's rotation_rate; lsblk's rota is only the fallback,
// because it is wrong for some USB flash devices. A rotation_rate above 0
// means HDD. 0 means SSD only for ATA (word 217 = 1); for SCSI devices
// smartctl's JSON also reports 0 when the rate is not reported (seen with
// QEMU disks), so lsblk decides there.
func driveType(dk disk, s *smartJSON) string {
	if dk.Tran == "nvme" || strings.HasPrefix(dk.Name, "nvme") ||
		(s != nil && strings.EqualFold(s.Device.Protocol, "NVMe")) {
		return TypeNVMe
	}
	if s != nil && s.RotationRate != nil {
		switch {
		case *s.RotationRate > 0:
			return TypeHDD
		case strings.EqualFold(s.Device.Protocol, "ATA"):
			return TypeSSD
		}
	}
	if dk.Rota != nil {
		if *dk.Rota {
			return TypeHDD
		}
		return TypeSSD
	}
	return TypeUnknown
}

// classify returns the health of a drive whose S.M.A.R.T. data was read.
// The rules are deliberately conservative (docs/DRIVES.md).
func classify(typ string, s *smartJSON, temp *int) Health {
	var rs []Reason
	add := func(code, sev string, value, limit *int64, attr string) {
		rs = append(rs, Reason{Code: code, Severity: sev, Value: value, Limit: limit, Attribute: attr})
	}

	if s.SmartStatus != nil && s.SmartStatus.Passed != nil && !*s.SmartStatus.Passed {
		add(ReasonSmartFailed, HealthCritical, nil, nil, "")
	}

	if s.ATAAttributes != nil {
		for _, a := range s.ATAAttributes.Table {
			name := cleanText(a.Name)
			switch strings.ToLower(strings.TrimSpace(a.WhenFailed)) {
			case "now":
				add(ReasonAttributeFailing, HealthCritical, nil, nil, name)
			case "past":
				add(ReasonAttributeFailedPast, HealthWarning, nil, nil, name)
			}
			if code, ok := ataCounters[a.ID]; ok && a.Raw.Value != nil && *a.Raw.Value > 0 {
				add(code, HealthWarning, i64(*a.Raw.Value), nil, name)
			}
		}
	}

	if n := s.NVMeLog; n != nil {
		if n.CriticalWarning != nil && *n.CriticalWarning != 0 {
			add(ReasonNVMeCriticalWarning, HealthCritical, n.CriticalWarning, nil, "")
		}
		if n.MediaErrors != nil && *n.MediaErrors > 0 {
			add(ReasonNVMeMediaErrors, HealthWarning, n.MediaErrors, nil, "")
		}
		if n.PercentageUsed != nil {
			switch {
			case *n.PercentageUsed >= 100:
				add(ReasonNVMeWearHigh, HealthCritical, n.PercentageUsed, i64(100), "")
			case *n.PercentageUsed >= 90:
				add(ReasonNVMeWearHigh, HealthWarning, n.PercentageUsed, i64(90), "")
			}
		}
		if n.AvailableSpare != nil && n.AvailableSpareThreshold != nil && *n.AvailableSpareThreshold > 0 &&
			*n.AvailableSpare <= *n.AvailableSpareThreshold {
			add(ReasonNVMeSpareLow, HealthCritical, n.AvailableSpare, n.AvailableSpareThreshold, "")
		}
	}

	if temp != nil && *temp <= maxPlausibleTemp {
		if warn, crit, ok := temperatureLimits(typ, s); ok {
			switch {
			case *temp >= crit:
				add(ReasonTemperature, HealthCritical, i64(int64(*temp)), i64(int64(crit)), "")
			case *temp >= warn:
				add(ReasonTemperature, HealthWarning, i64(int64(*temp)), i64(int64(warn)), "")
			}
		}
	}

	h := Health{State: HealthOK, Reasons: rs}
	for _, r := range rs {
		if r.Severity == HealthCritical {
			h.State = HealthCritical
			break
		}
		h.State = HealthWarning
	}
	if h.Reasons == nil {
		h.Reasons = []Reason{}
	}
	return h
}

// temperatureLimits returns the warning and critical limit for a drive:
// the NVMe drive's own limits if reported, otherwise the per-type defaults.
func temperatureLimits(typ string, s *smartJSON) (warn, crit int, ok bool) {
	def, ok := tempLimits[typ]
	if !ok {
		return 0, 0, false
	}
	warn, crit = def[0], def[1]
	if typ == TypeNVMe && s != nil && s.Temperature != nil {
		if t := s.Temperature.OpLimitMax; t != nil && *t > 0 && *t <= maxPlausibleTemp {
			warn = *t
		}
		if t := s.Temperature.CriticalLimitMax; t != nil && *t > 0 && *t <= maxPlausibleTemp {
			crit = *t
		}
		if crit < warn {
			crit = warn
		}
	}
	return warn, crit, true
}

func i64(v int64) *int64 { return &v }

// buildDrive combines lsblk data, the smartctl result and the pool uses.
// withDetail adds the full S.M.A.R.T. data.
func buildDrive(dk disk, res smartResult, pools []PoolUse, withDetail bool) Drive {
	d := Drive{
		ID:        dk.Name,
		Path:      dk.Path,
		Model:     dk.Model,
		Serial:    dk.Serial,
		Size:      dk.Size,
		Transport: dk.Tran,
		USB:       dk.Tran == "usb",
		Smart:     Smart{State: res.State, ExitStatus: res.ExitStatus},
		Health:    Health{State: HealthUnknown, Reasons: []Reason{}},
		Pools:     pools,
	}
	if d.Pools == nil {
		d.Pools = []PoolUse{}
	}
	if !res.CheckedAt.IsZero() {
		at := res.CheckedAt
		d.Smart.CheckedAt = &at
	}
	s := res.data
	d.Type = driveType(dk, s)
	if s == nil {
		return d
	}
	if d.Model == "" {
		d.Model = cleanText(s.ModelName)
	}
	if d.Serial == "" {
		d.Serial = cleanText(s.SerialNumber)
	}
	if d.Size == 0 && s.UserCapacity != nil && s.UserCapacity.Bytes != nil {
		d.Size = *s.UserCapacity.Bytes
	}
	if res.State != SmartStateOK {
		if withDetail {
			d.Detail = detail(s)
		}
		return d
	}
	if s.SmartStatus != nil {
		d.Smart.Passed = s.SmartStatus.Passed
	}
	if s.Temperature != nil && s.Temperature.Current != nil {
		t := *s.Temperature.Current
		d.Temperature = &t
	}
	switch {
	case s.PowerOnTime != nil && s.PowerOnTime.Hours != nil:
		h := *s.PowerOnTime.Hours
		d.PowerOnHours = &h
	case s.NVMeLog != nil && s.NVMeLog.PowerOnHours != nil:
		h := *s.NVMeLog.PowerOnHours
		d.PowerOnHours = &h
	}
	d.Health = classify(d.Type, s, d.Temperature)
	if withDetail {
		d.Detail = detail(s)
	}
	return d
}

func detail(s *smartJSON) *Detail {
	det := &Detail{
		Protocol:     cleanText(s.Device.Protocol),
		ModelFamily:  cleanText(s.ModelFamily),
		Firmware:     cleanText(s.Firmware),
		RotationRate: s.RotationRate,
		Attributes:   []Attribute{},
		SelfTests:    []SelfTest{},
		Messages:     messages(s),
	}
	if det.Messages == nil {
		det.Messages = []string{}
	}
	if s.ATAAttributes != nil {
		for _, a := range s.ATAAttributes.Table {
			det.Attributes = append(det.Attributes, Attribute{
				ID: a.ID, Name: cleanText(a.Name), Value: a.Value, Worst: a.Worst, Thresh: a.Thresh,
				Raw: cleanText(a.Raw.String), WhenFailed: cleanText(a.WhenFailed), Prefailure: a.Flags.Prefailure,
			})
		}
	}
	if n := s.NVMeLog; n != nil {
		det.NVMe = &NVMeHealth{
			CriticalWarning: n.CriticalWarning, AvailableSpare: n.AvailableSpare,
			AvailableSpareThreshold: n.AvailableSpareThreshold, PercentageUsed: n.PercentageUsed,
			MediaErrors: n.MediaErrors, ErrorLogEntries: n.NumErrLogEntries, UnsafeShutdowns: n.UnsafeShutdowns,
			PowerCycles: n.PowerCycles, DataUnitsRead: n.DataUnitsRead, DataUnitsWritten: n.DataUnitsWritten,
		}
		if s.Temperature != nil {
			det.NVMe.WarningTemp, det.NVMe.CriticalTemp = s.Temperature.OpLimitMax, s.Temperature.CriticalLimitMax
		}
		det.ErrorLogCount = n.NumErrLogEntries
	}
	if l := s.ATAErrorLog; l != nil {
		switch {
		case l.Extended != nil && l.Extended.Count != nil:
			det.ErrorLogCount = l.Extended.Count
		case l.Summary != nil && l.Summary.Count != nil:
			det.ErrorLogCount = l.Summary.Count
		}
	}
	if l := s.ATASelfTestLog; l != nil {
		// Both logs hold the same tests: only one of them, never both.
		log := l.Extended
		if log == nil || len(log.Table) == 0 {
			log = l.Standard
		}
		if log == nil {
			log = &ataSelfTests{}
		}
		for _, t := range log.Table {
			det.SelfTests = append(det.SelfTests, SelfTest{
				Type: cleanText(t.Type.String), Status: cleanText(t.Status.String), Passed: t.Status.Passed, Hours: t.LifetimeHours,
			})
		}
	}
	if l := s.NVMeSelfTestLog; l != nil {
		for _, t := range l.Table {
			st := SelfTest{Type: cleanText(t.Code.String), Status: cleanText(t.Result.String), Hours: t.PowerOnHours}
			if t.Result.Value != nil {
				ok := *t.Result.Value == 0
				st.Passed = &ok
			}
			det.SelfTests = append(det.SelfTests, st)
		}
	}
	return det
}
