package main

import (
	"context"
	"flag"
	"log"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"

	"github.com/alserda-nl/terraform-provider-bitbucket/internal/provider"
)

// version is the release's version, its tag without the v, which GoReleaser sets when it builds one,
// and "dev" in a local build.
var version = "dev"

func main() {
	var debug bool
	flag.BoolVar(&debug, "debug", false, "run the provider with support for debuggers like delve")
	flag.Parse()

	err := providerserver.Serve(context.Background(), provider.New(version), providerserver.ServeOpts{
		Address: "registry.terraform.io/alserda-nl/bitbucket",
		Debug:   debug,
	})
	if err != nil {
		log.Fatal(err)
	}
}
