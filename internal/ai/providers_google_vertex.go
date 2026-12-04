package ai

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
