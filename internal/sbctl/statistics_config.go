package sbctl

import "sbctl/internal/traffic"

type InboundIdentity = traffic.InboundIdentity
type StatisticsManifest = traffic.StatisticsManifest

func validStatName(s string) bool { return traffic.ValidStatName(s) }
