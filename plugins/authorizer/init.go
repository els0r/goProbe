// Package authorizer enumerates the default authorizer plugin list. In-tree authorizers
// register themselves with plugins.RegisterAuthorizer from their init() and are included
// here via side-effect imports
package authorizer

import (
	_ "github.com/els0r/goProbe/v4/plugins/authorizer/header"
)
