package ai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

type GoogleVertexOptions struct {
	Base       StreamOptions
	ToolChoice *GoogleToolChoice
	Thinking   *GoogleThinking
	Project    *string
	Location   *string
}

func GoogleVertexOptionsFromBase(base StreamOptions) GoogleVertexOptions {
	return GoogleVertexOptions{Base: base}
}

const VertexAPIVersion = "v1"
const gcpVertexCredentialsMarker = "gcp-vertex-credentials"

func resolveGoogleVertexAPIKey(options GoogleVertexOptions) *string {
	var key string
	if options.Base.APIKey != nil {
		key = *options.Base.APIKey
	} else {
		key = os.Getenv("GOOGLE_CLOUD_API_KEY")
	}
	key = strings.TrimSpace(key)
	if key == "" || key == gcpVertexCredentialsMarker || strings.HasPrefix(key, "<") && strings.HasSuffix(key, ">") {
		return nil
	}
	return &key
}
func resolveGoogleVertexProject(options GoogleVertexOptions) (string, error) {
	if options.Project != nil {
		return *options.Project, nil
	}
	if v := os.Getenv("GOOGLE_CLOUD_PROJECT"); v != "" {
		return v, nil
	}
	if v := os.Getenv("GCLOUD_PROJECT"); v != "" {
		return v, nil
	}
	return "", fmt.Errorf("Vertex AI requires a project ID. Set GOOGLE_CLOUD_PROJECT/GCLOUD_PROJECT or pass project in options.")
}
func resolveGoogleVertexLocation(options GoogleVertexOptions) (string, error) {
	if options.Location != nil {
		return *options.Location, nil
	}
	if v := os.Getenv("GOOGLE_CLOUD_LOCATION"); v != "" {
		return v, nil
	}
	return "", fmt.Errorf("Vertex AI requires a location. Set GOOGLE_CLOUD_LOCATION or pass location in options.")
}
func resolveGoogleVertexADCToken() (string, error) {
	if v := strings.TrimSpace(os.Getenv("GOOGLE_OAUTH_ACCESS_TOKEN")); v != "" {
		return v, nil
	}
	out, err := exec.Command("gcloud", "auth", "print-access-token").Output()
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			return "", fmt.Errorf("gcloud auth print-access-token failed: %s", strings.TrimSpace(string(exit.Stderr)))
		}
		return "", fmt.Errorf("Failed to run gcloud for ADC access token: %w", err)
	}
	token := strings.TrimSpace(string(out))
	if token == "" {
		return "", fmt.Errorf("gcloud returned an empty access token")
	}
	return token, nil
}
func resolveGoogleVertexCustomBaseURL(base string) *string {
	trimmed := strings.TrimSpace(base)
	if trimmed == "" || strings.Contains(trimmed, "{location}") {
		return nil
	}
	return &trimmed
}
func baseURLIncludesGoogleAPIVersion(base string) bool {

	path := base
	if i := strings.Index(path, "://"); i >= 0 {
		rest := path[i+3:]
		if slash := strings.IndexByte(rest, '/'); slash >= 0 {
			path = rest[slash:]
		} else {
			path = ""
		}
	}
	for _, part := range strings.Split(path, "/") {
		if strings.HasPrefix(part, "v") {
			digits := strings.TrimPrefix(part, "v")
			if digits != "" {
				valid := true
				for _, r := range digits {
					if !(r >= '0' && r <= '9' || r == 'b' || r == 'e') {
						valid = false
						break
					}
				}
				if valid {
					return true
				}
			}
		}
	}
	return false
}

func buildGoogleVertexParams(model Model, input Context, options GoogleVertexOptions) map[string]any {
	return buildGenerateContentParams(model, input, options.Base, options.Thinking, options.ToolChoice)
}

func buildGoogleVertexStreamURL(model Model, options GoogleVertexOptions) (string, error) {
	if custom := resolveGoogleVertexCustomBaseURL(model.BaseURL); custom != nil {
		version := "/" + VertexAPIVersion
		if baseURLIncludesGoogleAPIVersion(*custom) {
			version = ""
		}
		return strings.TrimRight(*custom, "/") + version + "/models/" + model.ID + ":streamGenerateContent?alt=sse", nil
	}
	project, err := resolveGoogleVertexProject(options)
	if err != nil {
		return "", err
	}
	location, err := resolveGoogleVertexLocation(options)
	if err != nil {
		return "", err
	}
	return "https://aiplatform.googleapis.com/" + VertexAPIVersion + "/projects/" + project + "/locations/" + location + "/publishers/google/models/" + model.ID + ":streamGenerateContent?alt=sse", nil
}

func streamGoogleVertex(model Model, input Context, options *GoogleVertexOptions) *AssistantMessageEventStream {
	writer, reader := NewAssistantMessageEventStream()
	go func() {
		output := InitialAssistantMessage(APIGoogleVertex, model.Provider, model.ID)
		var opts GoogleVertexOptions
		if options != nil {
			opts = *options
		}
		base := opts.Base
		fail := func(err error) {
			if base.Signal != nil && base.Signal.Err() != nil {
				output.StopReason = types.StopReasonAborted
			} else {
				output.StopReason = types.StopReasonError
			}
			if err != nil {
				output.ErrorMessage = stringPointer(err.Error())
			}
			googleStreamEvent(writer, "error", map[string]any{"reason": ErrorReason(output.StopReason), "error": output})
			writer.End(&output)
		}
		ctx := base.Signal
		if ctx == nil {
			ctx = context.Background()
		}
		cancel := func() {}
		if base.TimeoutMS != nil && *base.TimeoutMS > 0 {
			ctx, cancel = context.WithTimeout(ctx, time.Duration(*base.TimeoutMS)*time.Millisecond)
		}
		defer cancel()
		if ctx.Err() != nil {
			fail(ctx.Err())
			return
		}
		payload, err := json.Marshal(buildGoogleVertexParams(model, input, opts))
		if err != nil {
			fail(err)
			return
		}
		if base.OnPayload != nil {
			if patched := base.OnPayload(payload, &model); patched != nil {
				payload = *patched
			}
		}
		url, err := buildGoogleVertexStreamURL(model, opts)
		if err != nil {
			fail(err)
			return
		}
		headers := make([][2]string, 0, len(model.Headers)+len(base.Headers)+2)
		for name, value := range model.Headers {
			headers = append(headers, [2]string{name, value})
		}
		for name, value := range base.Headers {
			replaced := false
			for i := range headers {
				if strings.EqualFold(headers[i][0], name) {
					headers[i][1] = value
					replaced = true
					break
				}
			}
			if !replaced {
				headers = append(headers, [2]string{name, value})
			}
		}
		if apiKey := resolveGoogleVertexAPIKey(opts); apiKey != nil {
			headers = append(headers, [2]string{"x-goog-api-key", *apiKey})
		} else {
			token, e := resolveGoogleVertexADCToken()
			if e != nil {
				fail(e)
				return
			}
			headers = append(headers, [2]string{"Authorization", "Bearer " + token})
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
		if err != nil {
			fail(err)
			return
		}
		req.Header.Set("Content-Type", "application/json")
		for _, header := range headers {
			req.Header.Set(header[0], header[1])
		}
		response, err := http.DefaultClient.Do(req)
		if err != nil {
			fail(err)
			return
		}
		defer response.Body.Close()
		if base.OnResponse != nil {
			responseHeaders := map[string]string{}
			for name, values := range response.Header {
				responseHeaders[name] = strings.Join(values, ",")
			}
			base.OnResponse(types.ProviderResponse{Status: uint16(response.StatusCode), Headers: responseHeaders}, &model)
		}
		if response.StatusCode >= 400 {
			body, _ := io.ReadAll(response.Body)
			fail(fmt.Errorf("Google Vertex API error (%d): %s", response.StatusCode, strings.TrimSpace(string(body))))
			return
		}
		googleStreamEvent(writer, "start", map[string]any{"partial": output})
		state := NewGoogleStreamState()
		decoder := NewSseDecoder()
		process := func(event ServerSentEvent) error {
			if strings.TrimSpace(event.Data) == "" {
				return nil
			}
			parsed, e := parseJSONWithRepair(event.Data)
			if e != nil {
				return fmt.Errorf("Could not parse Vertex SSE chunk: %w", e)
			}
			return state.HandleChunk(parsed, &model, &output, writer)
		}
		buffer := make([]byte, 4096)
		bodyReader := bufio.NewReader(response.Body)
		for {
			n, readErr := bodyReader.Read(buffer)
			if n > 0 {
				for _, event := range decoder.PushText(string(buffer[:n])) {
					if e := process(event); e != nil {
						fail(e)
						return
					}
				}
			}
			if readErr != nil {
				if readErr != io.EOF {
					fail(readErr)
					return
				}
				break
			}
		}
		for _, event := range decoder.Finish() {
			if e := process(event); e != nil {
				fail(e)
				return
			}
		}
		state.Finish(&output, writer)
		if ctx.Err() != nil {
			fail(ctx.Err())
			return
		}
		if output.StopReason == types.StopReasonError || output.StopReason == types.StopReasonAborted {
			fail(fmt.Errorf("Google Vertex stream ended with stop reason %q", output.StopReason))
			return
		}
		googleStreamEvent(writer, "done", map[string]any{"reason": DoneReason(output.StopReason), "message": output})
		writer.End(nil)
	}()
	return reader
}
func StreamGoogleVertex(model Model, input Context, options *GoogleVertexOptions) *AssistantMessageEventStream {
	return streamGoogleVertex(model, input, options)
}
func streamSimpleGoogleVertex(model Model, input Context, options *SimpleStreamOptions) *AssistantMessageEventStream {
	base := buildBaseOptions(model, options, nil)
	thinking := resolveSimpleGoogleThinking(&model, options)
	opts := GoogleVertexOptions{Base: base, Thinking: &thinking}
	return streamGoogleVertex(model, input, &opts)
}

type GoogleVertexProvider struct{}

func (GoogleVertexProvider) API() string { return APIGoogleVertex }
func (GoogleVertexProvider) Stream(model Model, input Context, options *StreamOptions) *AssistantMessageEventStream {
	var opts *GoogleVertexOptions
	if options != nil {
		value := GoogleVertexOptionsFromBase(*options)
		opts = &value
	}
	return streamGoogleVertex(model, input, opts)
}
func (GoogleVertexProvider) StreamSimple(model Model, input Context, options *SimpleStreamOptions) *AssistantMessageEventStream {
	return streamSimpleGoogleVertex(model, input, options)
}
