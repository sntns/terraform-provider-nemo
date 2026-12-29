package provider

import (
	"github.com/sntns/nemo/pkg/engine"
)

// nemoStackResource is the resource nemo_stack. Its operations are in the files
// resource_nemo_stack_*.go.
type nemoStackResource struct {
	engine       *engine.Engine
	providerData *nemoProviderData
}
