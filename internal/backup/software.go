package backup

import "felis.lolicon.best/internal/software"

// Software names the server software a world last ran with.
type Software struct {
	Type             string `json:"type"`
	MinecraftVersion string `json:"minecraftVersion,omitempty"`
	Build            string `json:"build,omitempty"`
}

// WorldSoftware is nil for a world without a readable installation record.
func WorldSoftware(worldDir string) *Software {
	installed, err := software.ReadRecord(worldDir)
	if err != nil || installed == nil {
		return nil
	}
	s := installed.Plan.Spec
	return &Software{Type: string(s.Type), MinecraftVersion: s.MinecraftVersion, Build: s.Build}
}
