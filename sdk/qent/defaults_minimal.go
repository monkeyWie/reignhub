//go:build qent_minimal || js

package qent

import "github.com/monkeyWie/qent/provider"

func defaults(c Config) []provider.Transport { return nil }
