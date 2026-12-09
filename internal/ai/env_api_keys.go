package ai

import "os"

func GetAPIKeyEnvVars(provider string) []string {
	switch provider {
	case "anthropic":
		return []string{"ANTHROPIC_OAUTH_TOKEN", "ANTHROPIC_API_KEY"}
	case "openai":
		return []string{"OPENAI_API_KEY"}
	case "deepseek":
		return []string{"DEEPSEEK_API_KEY"}
	case "openrouter":
		return []string{"OPENROUTER_API_KEY"}
	case "orcarouter":
		return []string{"ORCAROUTER_API_KEY"}
	default:
		return nil
	}
}
func FindEnvKeys(provider string) []string {
	vars := GetAPIKeyEnvVars(provider)
	found := []string{}
	for _, v := range vars {
		if os.Getenv(v) != "" {
			found = append(found, v)
		}
	}
	if len(found) == 0 {
		return nil
	}
	return found
}
func GetEnvAPIKey(provider string) string {
	if keys := FindEnvKeys(provider); len(keys) > 0 {
		return os.Getenv(keys[0])
	}
	return ""
}
