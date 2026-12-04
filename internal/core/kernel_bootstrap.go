package core

import (
	"fmt"
	"sync"
)

type PythonExtraPackage struct{ UVArg, ImportName, PromptLabel string }

var DefaultRLMExtraPackages = [...]PythonExtraPackage{{"requests", "requests", "requests"}, {"httpx", "httpx", "httpx"}, {"pyyaml", "yaml", "yaml (PyYAML)"}, {"tomli", "tomli", "tomli"}, {"python-dotenv", "dotenv", "dotenv (python-dotenv)"}, {"pandas", "pandas", "pandas"}, {"numpy", "numpy", "numpy"}, {"scipy", "scipy", "scipy"}, {"beautifulsoup4", "bs4", "bs4 (Beautiful Soup)"}, {"lxml", "lxml", "lxml"}, {"pydantic", "pydantic", "pydantic"}, {"tyro", "tyro", "tyro"}}

func DefaultRLMExtraUVArgs() []string {
	out := make([]string, 0, len(DefaultRLMExtraPackages))
	for _, p := range DefaultRLMExtraPackages {
		out = append(out, p.UVArg)
	}
	return out
}
func DefaultRLMExtraImportLabels() []string {
	out := make([]string, 0, len(DefaultRLMExtraPackages))
	for _, p := range DefaultRLMExtraPackages {
		out = append(out, p.PromptLabel)
	}
	return out
}

type KernelBootstrapProgressHandler func(string)
type EnsureKernelPythonOptions struct {
	PythonSkills []KernelPythonSkill
	OnProgress   KernelBootstrapProgressHandler
}

func (o EnsureKernelPythonOptions) Report(message string) {
	if o.OnProgress != nil {
		o.OnProgress(message)
	} else {
		fmt.Println(message)
	}
}

var bootstrapState struct {
	sync.Mutex
	Inflight bool
}
