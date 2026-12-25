//go:build ios || android || (!windows && !linux && !darwin)

package agentcli

import (
	"context"
	"errors"
	"net"
)

func listen() (net.Listener, error)          { return nil, errors.ErrUnsupported }
func dial(context.Context) (net.Conn, error) { return nil, errors.ErrUnsupported }

func linkSkillDir(string, string) error { return errors.ErrUnsupported }
