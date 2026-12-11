package sbctl

// Sections of the sing-box configuration that can be replaced as a whole.
// Inbounds belong to protocol management. Outbounds carry credentials, so they
// are listed without them and are not edited here.
var configSections = []string{"log", "dns", "ntp", "route"}

const maxConfigSection = 200 * 1024

type ConfigChange struct {
	BaseHash string `json:"base_hash"`
	Section  string `json:"section"`
	Content  M      `json:"content"`
}

func (c ConfigChange) Validate() {
	if !hashRE.MatchString(c.BaseHash) || !contains(configSections, c.Section) || c.Content == nil {
		fail("INVALID_REQUEST", "配置片段或版本无效", 422)
	}
	if len(canonical(c.Content)) > maxConfigSection {
		fail("INVALID_REQUEST", "配置片段超过 200 KiB", 422)
	}
}
