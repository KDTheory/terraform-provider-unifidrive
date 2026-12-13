// Command terraform-provider-unifidrive is a Terraform provider for the
// shared drives and NFS permissions of a UniFi Drive NAS, driven through the
// private (undocumented) API of the UniFi Drive web application.
package main

import (
	"context"
	"flag"
	"log"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"

	"github.com/KDTheory/terraform-provider-unifidrive/internal/provider"
)

// version is set at build time by goreleaser:
// -ldflags "-X main.version=0.1.0".
var version = "dev"

func main() {
	var debug bool
	flag.BoolVar(&debug, "debug", false, "set to true to run the provider with support for debuggers like delve")
	flag.Parse()

	opts := providerserver.ServeOpts{
		Address: "registry.terraform.io/kdtheory/unifidrive",
		Debug:   debug,
	}

	if err := providerserver.Serve(context.Background(), provider.New(version), opts); err != nil {
		log.Fatal(err.Error())
	}
}
