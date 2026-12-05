package core

import (
	"fmt"

	"github.com/csmoke66/beehive/internal/types"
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
	if in.ImageModelReference == nil {
		return nil, fmt.Errorf(`This turn attaches images, but the selected model (%s/%s) does not accept image input.

Pick one:
- Switch the session model to an image-capable one in /settings > Models > Primary model, or
- Set imageModel in settings.json to an image-capable model ("provider/model-id" or a bare id), e.g. "anthropic/claude-sonnet-4-5"

Then resend the message. Without it the request would silently drop the images.`, in.SessionModel.Provider, in.SessionModel.ID)
	}
	reference := *in.ImageModelReference
	model := FindExactModelReferenceMatch(reference, in.AvailableModels)
	if model == nil || !takesImageInput(model) || in.HasConfiguredAuth == nil || !in.HasConfiguredAuth(model) {
		return nil, fmt.Errorf(`imageModel "%s" could not be resolved to an available, image-capable, authenticated model.

Fix the imageModel setting (settings.json) or authenticate the provider, then resend the message.`, reference)
	}
	var serviceTier *types.ServiceTier
	if in.ServiceTier != nil {
		tier := *in.ServiceTier
		if tier == types.ServiceTierPriority && !types.SupportsFastMode(model) {
			tier = types.ServiceTierDefault
		}
		serviceTier = &tier
	}
	return &ResolvedImageModel{
		Model:         cloneModel(*model),
		ThinkingLevel: types.ClampThinkingLevel(model, in.ThinkingLevel),
		ServiceTier:   serviceTier,
	}, nil
}

func takesImageInput(model *types.Model) bool {
	for _, input := range model.Input {
		if input == types.ModelInputImage {
			return true
		}
	}
	return false
}
