//go:build !js

package hubui

func (s *State) installWorkspaceNavigation() {
	if isMobile(s.cx) {
		s.cx.OnBackPress(s.workspaceBack)
	}
}
