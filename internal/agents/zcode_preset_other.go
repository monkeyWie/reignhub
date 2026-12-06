//go:build !darwin

package agents

import "github.com/monkeyWie/reignhub/internal/config"

func zcodePreset() config.Agent { return zcodeCLI() }
