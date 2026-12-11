package main

import (
	"context"
	"flag"
	"log"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"

	"github.com/desyncdotdev/terraform-provider-mijnhost/internal/provider"
)

// The docs are built from the provider, so the catalog of data sources comes first.
//
//go:generate go run ./tools/providergen -prune
//go:generate go tool tfplugindocs generate --provider-name mijnhost

// version is set by goreleaser.
var version = "dev"

func main() {
	var debug bool
	flag.BoolVar(&debug, "debug", false, "run the provider with support for debuggers such as delve")
	flag.Parse()

	err := providerserver.Serve(context.Background(), provider.New(version), providerserver.ServeOpts{
		Address: "registry.opentofu.org/desyncdotdev/mijnhost",
		Debug:   debug,
	})
	if err != nil {
		log.Fatal(err)
	}
}
