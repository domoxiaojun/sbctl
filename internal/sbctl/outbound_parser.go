package sbctl

import "sbctl/internal/singbox"

type ParsedOutboundItem = singbox.ParsedOutboundItem
type OutboundParseResult = singbox.OutboundParseResult

func ParseMultiFormatOutbounds(rawText string) OutboundParseResult {
	return singbox.ParseMultiFormatOutbounds(rawText)
}

func sanitizeOutboundTag(name, fallbackProto, server string, port int) string {
	return singbox.SanitizeOutboundTag(name, fallbackProto, server, port)
}

func firstNonEmptyStr(vals ...string) string {
	return singbox.FirstNonEmptyStr(vals...)
}
