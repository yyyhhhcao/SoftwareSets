package app

import "github.com/egoist/mygo/ui"

// layoutDensityBar shares the three familiar grid controls across platforms.
func layoutDensityBar(c *ui.Context, scope string, value *string) {
	ui.Row(c.Key(scope+"-density")).Height(32).Padding(3, 4).Gap(2).Radius(16).AlignItems(ui.Center).Background(pal.pillBg).Border(1, pal.pillBorder).Children(func() {
		for _, spec := range biliGridSpecs {
			b := ui.ButtonBase(c.Key(scope+"-density-"+spec.label)).Size(30, 26).Radius(13).Center().FocusRing(false).Label(tl(spec.label)).Tooltip(tl(spec.label))
			active := normalizeBiliGridDensity(*value) == spec.key
			if active {
				b.Background(pal.accent.Alpha(0.18)).Border(1, pal.accent.Alpha(0.4))
			}
			b.Children(func() { ui.Icon(c, spec.icon).Size(14, 14).TextColor(onOff(active, pal.accent, pal.muted)) })
			if b.Clicked() {
				*value = spec.key
			}
		}
	})
}
