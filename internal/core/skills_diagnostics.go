package core

type ResourceCollision struct {
	ResourceType string `json:"resourceType"`
	Name         string `json:"name"`
	WinnerPath   string `json:"winnerPath"`
	LoserPath    string `json:"loserPath"`
}
type ResourceDiagnostic struct {
	Type      string             `json:"type"`
	Message   string             `json:"message"`
	Path      *string            `json:"path,omitempty"`
	Collision *ResourceCollision `json:"collision,omitempty"`
}

func WarningDiagnostic(message string, path *string) ResourceDiagnostic {
	return ResourceDiagnostic{Type: "warning", Message: message, Path: path}
}
func ErrorDiagnostic(message string, path *string) ResourceDiagnostic {
	return ResourceDiagnostic{Type: "error", Message: message, Path: path}
}
func CollisionDiagnostic(message, path string, c ResourceCollision) ResourceDiagnostic {
	return ResourceDiagnostic{Type: "collision", Message: message, Path: &path, Collision: &c}
}
