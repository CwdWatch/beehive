package core

type KernelPythonSkill struct {
	Name          string `json:"name"`
	ImportName    string `json:"importName"`
	PackagePath   string `json:"packagePath"`
	PyprojectPath string `json:"pyprojectPath"`
}

var controllerBackedSkills = map[string]string{"agent-message": "agent_message.send", "agent-observe": "agent_observe.list", "rlm-heartbeat": "rlm_heartbeat.create"}

func ModelVisibleSkills(skills []Skill, handlers map[string]bool) []Skill {
	out := make([]Skill, 0, len(skills))
	for _, s := range skills {
		if request, ok := controllerBackedSkills[s.Name]; ok && !handlers[request] {
			continue
		}
		out = append(out, s)
	}
	return out
}
func KernelPythonSkills(skills []Skill) []KernelPythonSkill {
	out := []KernelPythonSkill{}
	for _, s := range skills {
		if s.Python == nil {
			continue
		}
		out = append(out, KernelPythonSkill{Name: s.Name, ImportName: s.Python.ImportName, PackagePath: s.Python.PackagePath, PyprojectPath: s.Python.PyprojectPath})
	}
	return out
}
