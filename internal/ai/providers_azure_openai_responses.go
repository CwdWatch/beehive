package ai

import (
	"fmt"
	"net/url"
	"os"
	"strings"
)

const APIAzureOpenAIResponses = "azure-openai-responses"

func ParseDeploymentNameMap(value string) map[string]string {
	m := map[string]string{}
	for _, entry := range strings.Split(value, ",") {
		p := strings.SplitN(strings.TrimSpace(entry), "=", 2)
		if len(p) != 2 || strings.TrimSpace(p[0]) == "" || strings.TrimSpace(p[1]) == "" {
			continue
		}
		m[strings.TrimSpace(p[0])] = strings.TrimSpace(p[1])
	}
	return m
}
func ResolveDeploymentName(modelID string, explicit *string) string {
	if explicit != nil {
		return *explicit
	}
	if deployment, ok := ParseDeploymentNameMap(os.Getenv("AZURE_OPENAI_DEPLOYMENT_NAME_MAP"))[modelID]; ok {
		return deployment
	}
	return modelID
}
func NormalizeAzureBaseURL(baseURL string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("Invalid Azure OpenAI base URL: %s", baseURL)
	}
	host := u.Hostname()
	path := strings.TrimRight(u.Path, "/")
	if strings.HasSuffix(host, ".openai.azure.com") || strings.HasSuffix(host, ".cognitiveservices.azure.com") {
		if path == "" || path == "/openai" {
			u.Path = "/openai/v1"
			u.RawQuery = ""
			return strings.TrimRight(u.String(), "/"), nil
		}
	}
	return trimmed, nil
}
func BuildDefaultAzureBaseURL(resource string) string {
	return "https://" + resource + ".openai.azure.com/openai/v1"
}
func ResolveAzureResponsesURL(modelBaseURL, baseURL, resourceName, apiVersion string) (string, error) {
	if apiVersion == "" {
		apiVersion = os.Getenv("AZURE_OPENAI_API_VERSION")
	}
	if apiVersion == "" {
		apiVersion = "v1"
	}
	if baseURL == "" {
		baseURL = os.Getenv("AZURE_OPENAI_BASE_URL")
	}
	if resourceName == "" {
		resourceName = os.Getenv("AZURE_OPENAI_RESOURCE_NAME")
	}
	if baseURL == "" && resourceName != "" {
		baseURL = BuildDefaultAzureBaseURL(resourceName)
	}
	if baseURL == "" {
		baseURL = modelBaseURL
	}
	if baseURL == "" {
		return "", fmt.Errorf("Azure OpenAI base URL is required. Set AZURE_OPENAI_BASE_URL or AZURE_OPENAI_RESOURCE_NAME, or pass azureBaseUrl, azureResourceName, or model.baseUrl.")
	}
	normalized, err := NormalizeAzureBaseURL(baseURL)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(normalized, "/") + "/responses?api-version=" + url.QueryEscape(apiVersion), nil
}

func BuildAzureResponsesParams(deployment string, input []any, options map[string]any) map[string]any {
	params := map[string]any{"model": deployment, "input": input, "stream": true, "store": false}
	if retention, ok := options["cache_retention"].(string); !ok || retention != "none" {
		if key, ok := options["session_id"].(string); ok && key != "" {
			params["prompt_cache_key"] = key
		}
	}
	if value, ok := options["max_tokens"]; ok {
		params["max_output_tokens"] = value
	}
	for _, key := range []string{"temperature", "tools", "reasoning", "service_tier", "include"} {
		if value, ok := options[key]; ok {
			params[key] = value
		}
	}
	return params
}
