package power

import (
	"context"
	"fmt"
	"os/exec"
	"time"
)

type Action string

const (
	ActionReboot   Action = "reboot"
	ActionShutdown Action = "poweroff"
)

func Execute(action Action) error {
	switch action {
	case ActionReboot, ActionShutdown:
	default:
		return fmt.Errorf("unsupported action: %s", action)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "sudo", "-n", "/usr/bin/systemctl", string(action))
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemctl %s failed: %w (%s)", action, err, string(out))
	}
	return nil
}
