package watcher

// Workers is how many panes have a worker right now. A worker lives only while
// its pane has something to do.
func (w *Watcher) Workers() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.workers)
}
