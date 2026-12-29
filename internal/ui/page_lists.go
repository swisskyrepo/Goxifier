package ui

import (
	"image/color"
	"strconv"

	"gioui.org/layout"

	"goxifier/internal/engine"
	"goxifier/internal/logx"
)

// connColumns are the flex weights of the live connection table.
var connColumns = []struct {
	title  string
	weight float32
}{
	{"Application", 1.3},
	{"PID", 0.5},
	{"Target", 2.4},
	{"Rule", 1.2},
	{"Proxy", 1.8},
	{"Age", 0.6},
	{"Sent", 0.7},
	{"Received", 0.8},
}

func (a *App) connectionsPage(gtx layout.Context) layout.Dimensions {
	t := a.th
	a.mu.Lock()
	rows := make([]engine.ConnRow, len(a.conns))
	copy(rows, a.conns)
	a.mu.Unlock()

	subtitle := "Flows the engine is currently tunnelling."
	if !a.eng.Running() {
		subtitle = "The engine is stopped, so there is nothing to show."
	}

	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(a.header("Connections", subtitle)),
		spacer(18),
		layout.Rigid(a.tableHead()),
		spacer(6),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			if len(rows) == 0 {
				return a.emptyState("Nothing active right now")(gtx)
			}
			return a.scrollable(pageConnections, len(rows), func(gtx layout.Context, i int) layout.Dimensions {
				r := rows[i]
				cells := []string{
					truncate(r.App, 26),
					strconv.FormatUint(uint64(r.PID), 10),
					truncate(r.Target, 44),
					truncate(r.Rule, 22),
					truncate(r.Proxy, 34),
					r.Age.String(),
					humanBytes(r.BytesUp),
					humanBytes(r.BytesDown),
				}
				return layout.Inset{Bottom: 6, Right: 8}.Layout(gtx,
					a.tableRow(cells, t.C.Text))
			})(gtx)
		}),
	)
}

func (a *App) tableHead() layout.Widget {
	t := a.th
	return func(gtx layout.Context) layout.Dimensions {
		return layout.Inset{Left: 16, Right: 24}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			children := make([]layout.FlexChild, 0, len(connColumns))
			for _, c := range connColumns {
				c := c
				children = append(children, layout.Flexed(c.weight, t.eyebrow(c.title).Layout))
			}
			return layout.Flex{}.Layout(gtx, children...)
		})
	}
}

func (a *App) tableRow(cells []string, col color.NRGBA) layout.Widget {
	t := a.th
	return background(t.C.Surface, 9, func(gtx layout.Context) layout.Dimensions {
		return layout.Inset{Top: 11, Bottom: 11, Left: 16, Right: 16}.Layout(gtx,
			func(gtx layout.Context) layout.Dimensions {
				children := make([]layout.FlexChild, 0, len(cells))
				for i, s := range cells {
					s := s
					w := float32(1)
					if i < len(connColumns) {
						w = connColumns[i].weight
					}
					children = append(children, layout.Flexed(w, func(gtx layout.Context) layout.Dimensions {
						return layout.Inset{Right: 8}.Layout(gtx, t.text(13, col, s).Layout)
					}))
				}
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx, children...)
			})
	})
}

func (a *App) emptyState(msg string) layout.Widget {
	t := a.th
	return func(gtx layout.Context) layout.Dimensions {
		return layout.Center.Layout(gtx, t.muted(msg).Layout)
	}
}

// -------------------------------------------------------------------- log ---

func (a *App) logPage(gtx layout.Context) layout.Dimensions {
	t := a.th
	if a.clearLog.Clicked(gtx) {
		a.mu.Lock()
		a.logs = nil
		a.mu.Unlock()
		a.lg.Clear()
	}

	a.mu.Lock()
	records := make([]logx.Record, len(a.logs))
	copy(records, a.logs)
	a.mu.Unlock()

	// Read after the copy, so the export is exactly what the page is showing.
	if a.exportLog.Clicked(gtx) {
		a.exportLogTo(records)
	}

	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(a.header("Log", "Newest first. Routing decisions appear here as connections are made.",
			t.button(&a.clearLog, btnGhost, "Clear"),
			t.iconAction(&a.exportLog, iconExport, btnGhost, "Export as CSV"),
		)),
		spacer(18),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			if len(records) == 0 {
				return a.emptyState("No events yet")(gtx)
			}
			return a.scrollable(pageLog, len(records), func(gtx layout.Context, i int) layout.Dimensions {
				// Reverse so the most recent event is at the top.
				r := records[len(records)-1-i]
				return layout.Inset{Bottom: 6, Right: 8}.Layout(gtx, a.logRow(r))
			})(gtx)
		}),
	)
}

func (a *App) logRow(r logx.Record) layout.Widget {
	t := a.th
	return background(t.C.Surface, 9, func(gtx layout.Context) layout.Dimensions {
		return layout.Inset{Top: 11, Bottom: 11, Left: 16, Right: 16}.Layout(gtx,
			func(gtx layout.Context) layout.Dimensions {
				col := t.C.TextMuted
				switch r.Kind {
				case logx.KindError:
					col = t.C.Danger
				case logx.KindWarn:
					col = t.C.Amber
				case logx.KindConn:
					col = t.C.Green
				}
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(t.text(12, t.C.TextDim, logx.Clock(r.Time)).Layout),
					hspacer(12),
					layout.Rigid(t.badge(r.Kind.String(), col)),
					hspacer(12),
					layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
						line := r.Text
						if r.App != "" {
							line = r.App + " → " + r.Target + "   " + r.Text
						}
						return t.text(13, t.C.Text, truncate(line, 150)).Layout(gtx)
					}),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						if r.Rule == "" {
							return layout.Dimensions{}
						}
						return t.text(12, t.C.TextDim, truncate(r.Rule, 22)).Layout(gtx)
					}),
				)
			})
	})
}
