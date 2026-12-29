// Command terraform-provider-nemo is the Terraform provider of nemo.
package main

import (
	"context"
	"flag"
	"log"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"

	"github.com/sntns/nemo/pkg/builtins"
	"github.com/sntns/nemo/pkg/engine"

	"github.com/sntns/terraform-provider-nemo/internal/provider"
)

//go:generate terraform fmt -recursive ./examples/
//go:generate go tool tfplugindocs generate --provider-name nemo

// version is the version of the release, which GoReleaser sets.
var version = "dev"

func main() {
	var debug bool
	flag.BoolVar(&debug, "debug", false, "run the provider for a debugger, such as delve")
	flag.Parse()

	// The records and the locks name the program that wrote them.
	nemoEngine, err := engine.New(
		engine.WithPlugins(builtins.Plugins()),
		engine.WithVersion("terraform-provider-nemo "+version),
	)
	if err != nil {
		log.Fatal(err)
	}

	err = providerserver.Serve(context.Background(), provider.New(version, nemoEngine), providerserver.ServeOpts{
		Address: "registry.terraform.io/sntns/nemo",
		Debug:   debug,
	})
	if err != nil {
		log.Fatal(err)
	}
}
