package term

import (
	api "github.com/samhvw8/termctl/internal/iterm2api"
	"google.golang.org/protobuf/proto"
)

// FocusedPane asks iTerm2 which window is key, takes that window's selected tab, and returns the
// tab's active session. FocusResponse gives one notification per window, per tab and per active
// session; ListSessions gives each window's selected tab.
func (b *ITerm2Backend) FocusedPane() (string, error) {
	r, err := b.call(&api.ClientOriginatedMessage{FocusRequest: &api.FocusRequest{}})
	if err != nil {
		return "", err
	}
	sess, err := b.sessions()
	if err != nil {
		return "", err
	}
	return focusedSession(r.GetFocusResponse(), sess)
}

func focusedSession(r *api.FocusResponse, sess []itermSession) (string, error) {
	window := ""
	active := map[string]string{} // tab -> its active session
	tabOf := map[string]string{}
	selected := map[string]string{} // window -> selected tab
	for _, s := range sess {
		tabOf[s.id] = s.tab
		selected[s.window] = s.selectedTab
	}
	for _, n := range r.GetNotifications() {
		if w := n.GetWindow(); w != nil && w.GetWindowStatus() != api.FocusChangedNotification_Window_TERMINAL_WINDOW_RESIGNED_KEY {
			window = w.GetWindowId()
		}
		if s := n.GetSession(); s != "" {
			active[tabOf[s]] = s
		}
	}
	if window == "" {
		return "", BackendErr("no iTerm2 window has focus; click the tab first")
	}
	tab := selected[window]
	if s := active[tab]; s != "" {
		return s, nil
	}
	return "", BackendErr("iTerm2 reported no active session in tab %s of window %s", tab, window)
}

// FocusPane selects p's tab and makes p its active session, without ordering its window front.
func (b *ITerm2Backend) FocusPane(p *Pane) error {
	_, err := b.call(&api.ClientOriginatedMessage{ActivateRequest: &api.ActivateRequest{
		SessionId: proto.String(p.Native), SelectTab: proto.Bool(true), SelectSession: proto.Bool(true),
	}})
	return err
}
