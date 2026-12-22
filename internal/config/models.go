package config

import mesh "github.com/AbhinavSingh95/mica-mesh/internal/runtime"

// CoderID identifies the release tested with serial function calls.
const CoderID = "qwen2.5-coder-7b-instruct-q4_k_m"

// ReleaseModel pins the download and the descriptor an Agent may advertise.
type ReleaseModel struct {
	mesh.Model
	Name    string
	Purpose string
	URL     string
	Size    int64
	Memory  ModelMemory
	// Larger contexts use the same verified weights and setup receipt.
	LargerContexts []ContextSize
}

// ContextSize pairs a tested runtime window with its measured memory cost.
type ContextSize struct {
	Tokens int
	Memory ModelMemory
}

// ModelMemory holds estimates from the packaged Metal runtime on an M4 Pro.
// The Metal working set includes the KV cache and shares physical RAM with
// the process. Never sum these values. Remeasure when changing the context,
// quantisation, runtime or batch settings.
type ModelMemory struct {
	WorkingSetMiB uint64
	MetalMiB      uint64
	KVCacheMiB    uint64
}

// ReleaseModels returns the choices in display order. The first entry remains
// the default for existing installations and their unqualified receipt names.
func ReleaseModels() []ReleaseModel {
	return []ReleaseModel{
		{
			Name:    "Qwen2.5 0.5B",
			Purpose: "Quick tests",
			Model: mesh.Model{
				ID:            "qwen2.5-0.5b-instruct-q4_k_m",
				SHA256:        "74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db",
				ContextTokens: 2048,
			},
			URL:    "https://huggingface.co/Qwen/Qwen2.5-0.5B-Instruct-GGUF/resolve/9217f5db79a29953eb74d5343926648285ec7e67/qwen2.5-0.5b-instruct-q4_k_m.gguf",
			Size:   491400032,
			Memory: ModelMemory{WorkingSetMiB: 676, MetalMiB: 521, KVCacheMiB: 24},
		},
		{
			Name:    "Qwen2.5 1.5B",
			Purpose: "General text",
			Model: mesh.Model{
				ID:            "qwen2.5-1.5b-instruct-q4_k_m",
				SHA256:        "6a1a2eb6d15622bf3c96857206351ba97e1af16c30d7a74ee38970e434e9407e",
				ContextTokens: 2048,
			},
			URL:    "https://huggingface.co/Qwen/Qwen2.5-1.5B-Instruct-GGUF/resolve/dd26da440ef0330c47919d1ecae0966d24022222/qwen2.5-1.5b-instruct-q4_k_m.gguf",
			Size:   1117320736,
			Memory: ModelMemory{WorkingSetMiB: 1311, MetalMiB: 1177, KVCacheMiB: 56},
		},
		{
			Name:    "Qwen2.5 Coder 7B",
			Purpose: "Code and review",
			Model: mesh.Model{
				ID:            CoderID,
				SHA256:        "509287f78cb4d4cf6b3843734733b914b2c158e43e22a7f4bf5e963800894d3c",
				ContextTokens: 8192,
			},
			URL:    "https://huggingface.co/Qwen/Qwen2.5-Coder-7B-Instruct-GGUF/resolve/13fb94bfda8c8cf22497dc57b78f391a9acb426a/qwen2.5-coder-7b-instruct-q4_k_m.gguf",
			Size:   4683073536,
			Memory: ModelMemory{WorkingSetMiB: 5131, MetalMiB: 4750, KVCacheMiB: 448},
			LargerContexts: []ContextSize{
				{Tokens: 16384, Memory: ModelMemory{WorkingSetMiB: 5593, MetalMiB: 5206, KVCacheMiB: 896}},
				{Tokens: 32768, Memory: ModelMemory{WorkingSetMiB: 6515, MetalMiB: 6118, KVCacheMiB: 1792}},
			},
		},
	}
}

// Context returns only measured sizes. The base descriptor stays stable for setup.
func (m ReleaseModel) Context(tokens int) (ContextSize, bool) {
	if tokens == m.ContextTokens {
		return ContextSize{Tokens: tokens, Memory: m.Memory}, true
	}
	for _, size := range m.LargerContexts {
		if size.Tokens == tokens {
			return size, true
		}
	}
	return ContextSize{}, false
}

// Fits leaves the packaged runtime's 1 GiB headroom in both shared budgets.
func (m ModelMemory) Fits(ramBytes, metalBytes uint64) bool {
	const marginMiB = 1024
	return metalBytes <= ramBytes && ramBytes>>20 >= m.WorkingSetMiB+marginMiB &&
		metalBytes>>20 >= m.MetalMiB+marginMiB
}

// RecommendedContext keeps the base size when either budget is unavailable.
func (m ReleaseModel) RecommendedContext(ramBytes, metalBytes uint64) ContextSize {
	best := ContextSize{Tokens: m.ContextTokens, Memory: m.Memory}
	for _, size := range m.LargerContexts {
		if size.Tokens > best.Tokens && size.Memory.Fits(ramBytes, metalBytes) {
			best = size
		}
	}
	return best
}

// AgentModel selects the runtime window once at launch, after asset verification.
// Manual descriptors keep the operator's exact context.
func (c Config) AgentModel(ramBytes, metalBytes uint64) mesh.Model {
	model := c.ModelDescriptor
	if c.ContextTokens != 0 {
		model.ContextTokens = c.ContextTokens
	} else if entry, ok := LookupModel(c.Model); ok && entry.Model == model {
		model.ContextTokens = entry.RecommendedContext(ramBytes, metalBytes).Tokens
	}
	return model
}

func LookupModel(id string) (ReleaseModel, bool) {
	for _, entry := range ReleaseModels() {
		if entry.ID == id {
			return entry, true
		}
	}
	return ReleaseModel{}, false
}
