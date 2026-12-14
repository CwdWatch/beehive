package core

import (
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestModelInputsFromConfigKeepsAudioAndFile(t *testing.T) {
	got := modelInputsFromConfig([]string{"text", "image", "file", "audio"})
	want := []types.ModelInput{types.ModelInputText, types.ModelInputImage, types.ModelInputFile, types.ModelInputAudio}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%v", got)
	}
}
