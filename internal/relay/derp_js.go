//go:build js

package relay

import (
	"context"
	"errors"
	"github.com/monkeyWie/qent/packet"
)

type meetingDERP struct{}

func (*meetingDERP) Close() {}
func (*meetingDERP) Handle(context.Context, *packet.Link, []byte) error {
	return errors.New("DERP requires a native node")
}
