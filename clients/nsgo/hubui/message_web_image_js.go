package hubui

import "net/http"

func configureWebImageRequest(req *http.Request) {
	req.Header.Set("js.fetch:credentials", "omit")
	req.Header.Set("js.fetch:redirect", "error")
}
