//go:build !windows

package tools

import "errors"

// containerWorks reports whether Windows' AppContainer sandbox works here: never off Windows.
var containerWorks = func() bool { return false }

// containerArgs is only for Windows.
func (t *terminal) containerArgs(_, _ []string, _ string, _ bool) ([]string, []string, error) {
	return nil, nil, errors.New("the AppContainer sandbox is only on Windows")
}
