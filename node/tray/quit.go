// SPDX-License-Identifier: Apache-2.0
package tray

import (
	"context"
	"fmt"
)

// QuitAnswer is the volunteer's answer to the question the tray asks on Quit (QuitQuestion).
type QuitAnswer int

const (
	QuitCancel      QuitAnswer = iota // keep the tray
	QuitStopEngine                    // stop the engine (frees the GPU), then close the tray: the default
	QuitKeepRunning                   // close the tray only; the node keeps running (a dedicated machine)
)

// QuitQuestion is the tray's question on Quit; Yes is QuitStopEngine, No QuitKeepRunning.
const QuitQuestion = "Stop the engine too?\n\n" +
	"Yes: stop the engine, which frees the GPU, and close this icon. The node is away until you " +
	"start the engine again (the AIs@home node entry in the Start menu brings the icon back) or the PC restarts.\n\n" +
	"No: close this icon only. The node keeps running and serving.\n\n" +
	"Cancel: keep this icon."

// Quit carries out the answer to QuitQuestion: whether the tray should close now. When stopping
// the engine fails it says why and the tray should stay, so the volunteer is never left without
// an icon and with the engine still running unawares.
func (c *Client) Quit(ctx context.Context, a QuitAnswer) (bool, error) {
	switch a {
	case QuitKeepRunning:
		return true, nil
	case QuitStopEngine:
	default:
		return false, nil
	}
	st, err := c.Status(ctx)
	if err != nil {
		return false, fmt.Errorf("the node agent does not answer (%v)", err)
	}
	if !FromStatus(st, nil).CanStop { // stopped already, or in the setup (where the menu has no Stop engine either)
		return true, nil
	}
	if _, err := c.Control(ctx, "stop-engine"); err != nil {
		return false, err
	}
	return true, nil
}
