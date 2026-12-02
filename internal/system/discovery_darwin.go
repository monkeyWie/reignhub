//go:build darwin && !ios

package system

import (
	"context"
	"errors"
	"runtime"
	"strconv"
	"sync"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"github.com/monkeyWie/reignhub/internal/provider"
)

var loadCodexAppKit = sync.OnceValue(func() error {
	_, err := purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	return err
})

var sel = objc.RegisterName

func appString(value string) objc.ID {
	return objc.ID(objc.GetClass("NSString")).Send(sel("stringWithUTF8String:"), value)
}

func appPool() func() {
	runtime.LockOSThread()
	pool := objc.ID(objc.GetClass("NSAutoreleasePool")).Send(sel("new"))
	return func() {
		pool.Send(sel("drain"))
		runtime.UnlockOSThread()
	}
}

func sameBundle(instance objc.ID, path objc.ID) bool {
	actual := instance.Send(sel("bundleURL")).Send(sel("path")).Send(sel("stringByStandardizingPath"))
	return objc.Send[bool](actual, sel("isEqualToString:"), path)
}

func Discover(ctx context.Context, app string) ([]provider.Instance, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if AppExecutable(app) == "" {
		return nil, nil
	}
	if err := loadCodexAppKit(); err != nil {
		return nil, err
	}
	defer appPool()()
	path := appString(app).Send(sel("stringByStandardizingPath"))
	bundle := objc.ID(objc.GetClass("NSBundle")).Send(sel("bundleWithPath:"), path)
	id := bundle.Send(sel("bundleIdentifier"))
	if id == 0 {
		return nil, errors.New("无法识别 Codex App 的应用标识")
	}
	apps := objc.ID(objc.GetClass("NSRunningApplication")).Send(sel("runningApplicationsWithBundleIdentifier:"), id)
	var out []provider.Instance
	for i := range objc.Send[uint](apps, sel("count")) {
		instance := apps.Send(sel("objectAtIndex:"), i)
		birth := instance.Send(sel("launchDate"))
		if objc.Send[bool](instance, sel("isTerminated")) || birth == 0 || !sameBundle(instance, path) {
			continue
		}
		out = append(out, provider.Instance{PID: int(objc.Send[int32](instance, sel("processIdentifier"))), Path: app,
			StartedAt: strconv.FormatFloat(objc.Send[float64](birth, sel("timeIntervalSince1970")), 'g', -1, 64)})
	}
	return out, nil
}
