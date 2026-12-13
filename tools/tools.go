//go:build generate

// Package tools pins the code generation tools of this repository.
package tools

import (
	_ "github.com/hashicorp/terraform-plugin-docs/cmd/tfplugindocs"
)

// Format the examples used in the documentation.
//go:generate terraform fmt -recursive ../examples/

// Generate the documentation in docs/.
//go:generate go run github.com/hashicorp/terraform-plugin-docs/cmd/tfplugindocs generate --provider-dir .. --provider-name unifidrive
