package backend

import (
	"context"
	"os"

	ipublish "github.com/sosuke-ai/tomoe-pc/internal/publish"
)

// autoPublish sends a just-saved session to the publishers set up with
// auto = true (none by default), in the background: a slow or failing
// service never holds up the save queue, and the session stays as saved.
func (a *App) autoPublish(id string) {
	go ipublish.Auto(context.Background(), id, os.Stdout)
}
