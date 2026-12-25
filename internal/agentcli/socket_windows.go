package agentcli

import (
	"context"
	"net"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

func endpoint() (string, string, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", "", err
	}
	sid := user.User.Sid.String()
	return `\\.\pipe\ReignHub-agent-` + sid, "D:P(D;;GA;;;NU)(A;;GA;;;" + sid + ")", nil
}
func listen() (net.Listener, error) {
	path, acl, err := endpoint()
	if err != nil {
		return nil, err
	}
	return winio.ListenPipe(path, &winio.PipeConfig{SecurityDescriptor: acl})
}
func dial(ctx context.Context) (net.Conn, error) {
	path, _, err := endpoint()
	if err != nil {
		return nil, err
	}
	return winio.DialPipeAccess(ctx, path, windows.FILE_READ_DATA|windows.FILE_WRITE_DATA|windows.SYNCHRONIZE)
}
