package ai

import (
	"time"
)

const OAuthLoginCancelled = LoginCancelled
const OAuthCancelPollInterval = 250 * time.Millisecond

func NowMS() int64 { return time.Now().UnixMilli() }
