package control

const CancelRead = "request.cancel"

func CancellableRead(method string) bool {
	return method == "preview.read" || method == "preview.request" || method == "preview.list" || method == "preview.check" || ReadOnly(method) || method == "watch" || method == "attachment.read" || method == "terminal.read" || method == "terminal.profiles" || method == "terminal.closeStatus"
}
