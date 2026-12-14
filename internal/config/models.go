package config

import mesh "github.com/AbhinavSingh95/mica-mesh/internal/runtime"

// ReleaseModel pins the exact bytes that setup may download and an Agent may
// advertise in a remote session. Operators select an ID from this list.
type ReleaseModel struct {
	mesh.Model
	Name string
	URL  string
	Size int64
}

func ReleaseModels() [2]ReleaseModel {
	return [2]ReleaseModel{
		{
			Name: "Qwen2.5 0.5B",
			Model: mesh.Model{
				ID:            "qwen2.5-0.5b-instruct-q4_k_m",
				SHA256:        "74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db",
				ContextTokens: 2048,
			},
			URL:  "https://huggingface.co/Qwen/Qwen2.5-0.5B-Instruct-GGUF/resolve/9217f5db79a29953eb74d5343926648285ec7e67/qwen2.5-0.5b-instruct-q4_k_m.gguf",
			Size: 491400032,
		},
		{
			Name: "Qwen2.5 1.5B",
			Model: mesh.Model{
				ID:            "qwen2.5-1.5b-instruct-q4_k_m",
				SHA256:        "6a1a2eb6d15622bf3c96857206351ba97e1af16c30d7a74ee38970e434e9407e",
				ContextTokens: 2048,
			},
			URL:  "https://huggingface.co/Qwen/Qwen2.5-1.5B-Instruct-GGUF/resolve/dd26da440ef0330c47919d1ecae0966d24022222/qwen2.5-1.5b-instruct-q4_k_m.gguf",
			Size: 1117320736,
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
