package core

import (
	"fmt"
	"github.com/csmoke66/beehive/internal/types"
	"strings"
)

type ResolvedImageModel struct {
	Model         types.Model
	ThinkingLevel types.ModelThinkingLevel
	ServiceTier   *types.ServiceTier
}
type ImageModelRoutingInputs struct {
	SessionModel        *types.Model
	ThinkingLevel       types.ModelThinkingLevel
	ServiceTier         *types.ServiceTier
	ImageModelReference *string
	AvailableModels     []types.Model
	HasConfiguredAuth   func(*types.Model) bool
	BlockImages         bool
}

func ResolveImageModelOverride(in ImageModelRoutingInputs) (*ResolvedImageModel, error) {
	if in.SessionModel == nil {
		return nil, fmt.Errorf("missing session model")
	}
	for _, input := range in.SessionModel.Input {
		if input == types.ModelInputImage {
			return nil, nil
		}
	}
	if in.BlockImages {
		return nil, nil
	}
	ref := ""
	if in.ImageModelReference != nil {
		ref = *in.ImageModelReference
	}
	if ref == "" {
		return nil, fmt.Errorf("This turn attaches images, but the selected model (%s/%s) does not accept image input.\n\nPick an image-capable model or set imageModel in settings.json, then resend the message.", in.SessionModel.Provider, in.SessionModel.ID)
	}
	var found *types.Model
	for i := range in.AvailableModels {
		m := &in.AvailableModels[i]
		if ref == m.Provider+"/"+m.ID || ref == m.ID {
			found = m
			break
		}
	}
	usable := found != nil
	if usable {
		usable = false
		for _, x := range found.Input {
			if x == types.ModelInputImage {
				usable = true
			}
		}
		if in.HasConfiguredAuth != nil {
			usable = usable && in.HasConfiguredAuth(found)
		}
	}
	if !usable {
		return nil, fmt.Errorf("imageModel %q could not be resolved to an available, image-capable, authenticated model.", ref)
	}
	level := in.ThinkingLevel
	if supported, ok := found.ThinkingLevelMap[level]; ok && supported == nil {
		level = types.ThinkingLevelMedium
	}
	tier := in.ServiceTier
	if tier != nil && *tier == types.ServiceTierPriority && !strings.HasPrefix(found.Provider, "openai") && found.Provider != "xai" {
		v := types.ServiceTierDefault
		tier = &v
	}
	return &ResolvedImageModel{Model: *found, ThinkingLevel: level, ServiceTier: tier}, nil
}
