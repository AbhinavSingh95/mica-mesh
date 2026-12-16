package config

import mesh "github.com/AbhinavSingh95/mica-mesh/internal/runtime"

// ReleaseModel pins the download and the descriptor an Agent may advertise.
type ReleaseModel struct {
	mesh.Model
	Name    string
	Purpose string
	URL     string
	Size    int64
	Memory  ModelMemory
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
				ID:            "qwen2.5-coder-7b-instruct-q4_k_m",
				SHA256:        "509287f78cb4d4cf6b3843734733b914b2c158e43e22a7f4bf5e963800894d3c",
				ContextTokens: 8192,
			},
			URL:    "https://huggingface.co/Qwen/Qwen2.5-Coder-7B-Instruct-GGUF/resolve/13fb94bfda8c8cf22497dc57b78f391a9acb426a/qwen2.5-coder-7b-instruct-q4_k_m.gguf",
			Size:   4683073536,
			Memory: ModelMemory{WorkingSetMiB: 5131, MetalMiB: 4750, KVCacheMiB: 448},
		},
	}
}

func LookupModel(id string) (ReleaseModel, bool) {
	for _, entry := range ReleaseModels() {
		if entry.ID == id {
			return entry, true
		}
	}
	return ReleaseModel{}, false
}
