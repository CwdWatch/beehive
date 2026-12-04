package core

import (
	"os"
	"strings"
)

type TelemetrySwitch struct {
	Kind         string
	EnabledValue bool
	Variable     string
}

func (s TelemetrySwitch) Enabled() bool {
	if s.Kind == "default" {
		return true
	}
	return s.EnabledValue
}
func (s TelemetrySwitch) Reason() string {
	switch s.Kind {
	case "default":
		return "on by default"
	case "settings":
		if s.EnabledValue {
			return "turned on in settings"
		}
		return "turned off in settings"
	case "env":
		if s.Variable == "BEEHIVE_TELEMETRY" {
			v := "0"
			if s.EnabledValue {
				v = "1"
			}
			onoff := "off"
			if s.EnabledValue {
				onoff = "on"
			}
			return "forced " + onoff + " by BEEHIVE_TELEMETRY=" + v
		}
		return "forced off by " + s.Variable
	}
	return ""
}

var TelemetrySwitchVars = [3]string{"BEEHIVE_OFFLINE", "DO_NOT_TRACK", "BEEHIVE_TELEMETRY"}

func boolOverride(v string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true, true
	case "0", "false", "no", "off":
		return false, true
	}
	return false, false
}

// ResolveTelemetrySwitch applies offline, do-not-track, explicit override, then settings precedence.
func ResolveTelemetrySwitch(setting *bool) TelemetrySwitch {
	for _, v := range TelemetrySwitchVars[:2] {
		if value, ok := os.LookupEnv(v); ok {
			if enabled, valid := boolOverride(value); valid && enabled {
				return TelemetrySwitch{Kind: "env", Variable: v}
			}
		}
	}
	if value, ok := os.LookupEnv("BEEHIVE_TELEMETRY"); ok {
		if enabled, valid := boolOverride(value); valid {
			return TelemetrySwitch{Kind: "env", Variable: "BEEHIVE_TELEMETRY", EnabledValue: enabled}
		}
	}
	if setting != nil {
		return TelemetrySwitch{Kind: "settings", EnabledValue: *setting}
	}
	return TelemetrySwitch{Kind: "default"}
}
