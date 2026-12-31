package file

// SetRemoveAll replaces how Prune removes a pane's directory.
func (s *Store) SetRemoveAll(fn func(string) error) { s.removeAll = fn }
