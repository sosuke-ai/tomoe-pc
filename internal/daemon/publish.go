package daemon

import (
	"context"
	"os"

	ipublish "github.com/sosuke-ai/tomoe-pc/internal/publish"
)

// autoPublish sends a just-saved meeting to the publishers set up with
// auto = true (none by default), in the background: a slow or failing
// service never holds up the save queue, and the meeting stays as saved.
func (d *Daemon) autoPublish(id string) {
	go ipublish.Auto(context.Background(), id, os.Stdout)
}
