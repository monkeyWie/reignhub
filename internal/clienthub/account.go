package clienthub

import (
	"context"

	"github.com/monkeyWie/reignhub/internal/device"
)

// Account calls use a device credential, never an OAuth cookie or a refresh
// token copied into the native application. The verified email login binds the authenticated device.
func (h *Hub) Account(ctx context.Context, service, name, action string, params device.AccountRequest) (any, error) {
	origin, err := device.ServiceURL(service)
	if err != nil {
		return nil, err
	}
	identity, err := h.identity(ctx, origin, name)
	if err != nil {
		return nil, err
	}
	result, err := device.AccountAction(ctx, origin, identity.Token, action, params)
	if !device.RegistrationRejected(err) {
		return result, err
	}
	identity, err = h.renewController(ctx, identity)
	if err != nil {
		return nil, err
	}
	return device.AccountAction(ctx, origin, identity.Token, action, params)
}

func (h *Hub) renewController(ctx context.Context, rejected device.Identity) (device.Identity, error) {
	h.identityMu.Lock()
	defer h.identityMu.Unlock()
	var current device.Identity
	if err := h.DB.LoadIdentity(rejected.Service, "controller", &current); err != nil {
		return current, err
	}
	if current.Token != rejected.Token {
		return current, nil
	}
	next, err := device.Register(ctx, rejected.Service, current, false)
	if err != nil {
		return current, err
	}
	return next, h.DB.SaveIdentity(rejected.Service, "controller", next)
}

// ControllerCredential supplies the companion identity to the local host's login request.
func (h *Hub) ControllerCredential(ctx context.Context, service, name string) (string, error) {
	i, err := h.identity(ctx, service, name)
	if err != nil {
		return "", err
	}
	// Desktop sign-in authenticates both devices before consuming the OTP.
	// Validate the companion separately so its rejection cannot reset the host.
	_, err = device.AccountAction(ctx, service, i.Token, "status", device.AccountRequest{})
	if device.RegistrationRejected(err) {
		i, err = h.renewController(ctx, i)
	}
	if err != nil {
		return "", err
	}
	return i.Token, nil
}
