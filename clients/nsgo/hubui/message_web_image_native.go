//go:build !js

package hubui

import "net/http"

// Native HTTP requests have no cookie jar and use the client's redirect policy.
func configureWebImageRequest(*http.Request) {}
