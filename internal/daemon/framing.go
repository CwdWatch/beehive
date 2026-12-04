package daemon

import "github.com/csmoke66/beehive/internal/types"

// Shared private-frame codec aliases the daemon's wire contract.
type PrivateFrameLimits = types.PrivateFrameLimits
type PrivateFrame = types.PrivateFrame
type PrivateFrameDecoder = types.PrivateFrameDecoder

const FramePrefixBytes = types.FramePrefixBytes

var DefaultPrivateFrameLimits = types.DefaultPrivateFrameLimits
var NewPrivateFrameDecoder = types.NewPrivateFrameDecoder
var EncodePrivateFrame = types.EncodePrivateFrame
