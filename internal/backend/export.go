package backend

// yourName is how exports name the user's own lines ([output] your_name).
func (a *App) yourName() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cfg == nil {
		return ""
	}
	return a.cfg.Output.YourName
}
