package app

// theaterDrawer hides a long-video player's side panel while the video fills
// the window, in 全屏 or 网页全屏 (a.theater, which 全屏 sets too), and puts
// back what it was once the video leaves it (#285): a panel that was open
// opens again, one closed stays closed. 展开栏 still opens it meanwhile.
type theaterDrawer struct {
	seen    bool // follow or start has run: theater is the state it saw
	theater bool
	before  bool // the panel's state before the video filled the window
}

// start is the panel's first state, from its default open: shut while the
// video fills the window, to open as open says once it leaves it.
func (d *theaterDrawer) start(theater, open bool) bool {
	*d = theaterDrawer{seen: true, theater: theater, before: open}
	return open && !theater
}

// follow moves open on as theater changed since it last ran. The first time
// it only looks: a panel some other code opened or shut is as it wants.
func (d *theaterDrawer) follow(theater bool, open *bool) {
	switch {
	case !d.seen:
		*d = theaterDrawer{seen: true, theater: theater, before: *open}
	case theater == d.theater:
	case theater:
		d.before, *open = *open, false
		d.theater = true
	default:
		*open = d.before
		d.theater = false
	}
}
