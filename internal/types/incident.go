package types

type IncidentSeverity uint8

const (
	IncidentSeverityCritical IncidentSeverity = iota
	IncidentSeverityError
	IncidentSeverityWarn
	IncidentSeverityInfo
)

func (s IncidentSeverity) AsStr() string {
	switch s {
	case IncidentSeverityCritical:
		return "critical"
	case IncidentSeverityError:
		return "error"
	case IncidentSeverityWarn:
		return "warn"
	default:
		return "info"
	}
}
func (s IncidentSeverity) Rank() uint8 {
	switch s {
	case IncidentSeverityCritical:
		return 3
	case IncidentSeverityError:
		return 2
	case IncidentSeverityWarn:
		return 1
	default:
		return 0
	}
}
func (s IncidentSeverity) String() string { return s.AsStr() }

type IncidentCategory uint8

const (
	IncidentCategorySupervisor IncidentCategory = iota
	IncidentCategoryAnomaly
	IncidentCategoryRecovery
)

func (c IncidentCategory) AsStr() string {
	switch c {
	case IncidentCategorySupervisor:
		return "supervisor"
	case IncidentCategoryAnomaly:
		return "anomaly"
	default:
		return "recovery"
	}
}

type IncidentLogEntry struct {
	TimeMs                int64
	Level, Component, Msg string
	SocketPath            *string
	Pid                   *int64
	Fields                OrderedObject
}
type IncidentEvent struct {
	TimeMs                       int64
	Severity                     IncidentSeverity
	Category                     IncidentCategory
	EventClass, Subject, Summary string
	Tokens                       []string
}

const TimeoutStallWindowMs int64 = 30 * 60 * 1000
