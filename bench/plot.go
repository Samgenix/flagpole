package main

import (
	"fmt"
	"log"
	"os"
	"slices"
	"strings"
)

// The charts are plain SVG written by hand: no plotting library. Each has a
// white background of its own, so it reads the same on a light and on a dark
// page, and every series differs in shape or pattern as well as in colour.
const (
	blue, orange = "#257de0", "#f47230"
	ink, muted   = "#191919", "#666666"
	grid         = "#e3e3e3"
	width        = 720
	height       = 400
	left, right  = 70, 30
	top, bottom  = 100, 60
)

type chart struct {
	b    strings.Builder
	yMax float64
}

func newChart(title, subtitle, yLabel string, yMax float64, ticks int) *chart {
	c := &chart{yMax: yMax}
	fmt.Fprintf(&c.b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" font-family="system-ui, -apple-system, 'Segoe UI', sans-serif" font-size="13" role="img" aria-label="%s">`+"\n", width, height, title)
	fmt.Fprintf(&c.b, `<defs><pattern id="hatch" width="6" height="6" patternUnits="userSpaceOnUse" patternTransform="rotate(45)"><rect width="6" height="6" fill="#fff"/><rect width="3" height="6" fill="%s"/></pattern></defs>`+"\n", orange)
	fmt.Fprintf(&c.b, `<rect width="%d" height="%d" fill="#ffffff"/>`+"\n", width, height)
	c.text(left, 26, "start", ink, 16, title)
	c.text(left, 46, "start", muted, 12, subtitle)
	for i := 0; i <= ticks; i++ {
		v := yMax * float64(i) / float64(ticks)
		fmt.Fprintf(&c.b, `<line x1="%d" x2="%d" y1="%.1f" y2="%.1f" stroke="%s"/>`+"\n", left, width-right, c.y(v), c.y(v), grid)
		c.text(left-8, c.y(v)+4, "end", muted, 12, trim(v))
	}
	fmt.Fprintf(&c.b, `<text x="16" y="%d" fill="%s" font-size="12" text-anchor="middle" transform="rotate(-90 16 %d)">%s</text>`+"\n", (top+height-bottom)/2, muted, (top+height-bottom)/2, yLabel)
	return c
}

func (c *chart) y(v float64) float64 {
	return float64(height-bottom) - v/c.yMax*float64(height-bottom-top)
}

func (c *chart) text(x, y float64, anchor, fill string, size int, s string) {
	s = strings.NewReplacer("&", "&amp;", "<", "&lt;").Replace(s)
	fmt.Fprintf(&c.b, `<text x="%.1f" y="%.1f" fill="%s" font-size="%d" text-anchor="%s">%s</text>`+"\n", x, y, fill, size, anchor, s)
}

func (c *chart) save(name string) {
	c.b.WriteString("</svg>\n")
	if err := os.WriteFile(results+"/"+name, []byte(c.b.String()), 0o644); err != nil {
		log.Fatal(err)
	}
	log.Printf("wrote %s/%s", results, name)
}

func trim(v float64) string {
	return strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%.2f", v), "0"), ".")
}

// bars draws groups of bars. Series 0 is solid blue, series 1 hatched orange.
func (c *chart) bars(xLabel string, groups, series []string, values [][]float64, notes [][]string) {
	slot := float64(width-left-right) / float64(len(groups))
	barW := min(70, slot*0.7/float64(len(series)))
	for g, name := range groups {
		x0 := float64(left) + slot*float64(g) + (slot-barW*float64(len(series))-2*float64(len(series)-1))/2
		for s := range series {
			v := values[g][s]
			x := x0 + float64(s)*(barW+2)
			fill := blue
			if s == 1 {
				fill = "url(#hatch)"
			}
			fmt.Fprintf(&c.b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" fill="%s" stroke="%s"/>`+"\n", x, c.y(v), barW, c.y(0)-c.y(v), fill, []string{blue, orange}[s])
			label := trim(v)
			if notes != nil && notes[g][s] != "" {
				label = notes[g][s]
			}
			c.text(x+barW/2, c.y(v)-6, "middle", ink, 12, label)
		}
		c.text(float64(left)+slot*(float64(g)+0.5), float64(height-bottom)+18, "middle", ink, 12, name)
	}
	c.text(float64(left+width-right)/2, float64(height)-14, "middle", muted, 12, xLabel)
	for s, name := range series {
		x := float64(left) + float64(s)*220
		y := 62.0
		fill := blue
		if s == 1 {
			fill = "url(#hatch)"
		}
		fmt.Fprintf(&c.b, `<rect x="%.1f" y="%.1f" width="14" height="12" fill="%s" stroke="%s"/>`+"\n", x, y, fill, []string{blue, orange}[s])
		c.text(x+20, y+11, "start", ink, 12, name)
	}
}

func plot() {
	summary()
	var p PropagationResult
	if load("propagation.json", &p) && len(p.Sizes) > 0 {
		top := 0.0
		for _, s := range p.Sizes {
			top = max(top, s.Stats.Max)
		}
		c := newChart("Time for a change to reach every pod",
			fmt.Sprintf("%d changes per fleet size; one-node kind cluster, %s, Docker with %.1f GB", p.Sizes[0].Changes, strings.Split(p.Meta.Machine, ",")[0], p.Meta.DockerMemGB),
			"seconds", float64(int(top/4)+1)*4, 4)
		slot := float64(width-left-right) / float64(len(p.Sizes))
		var p50, p99 []string
		for i, s := range p.Sizes {
			x := float64(left) + slot*(float64(i)+0.5)
			p50 = append(p50, fmt.Sprintf("%.1f,%.1f", x, c.y(s.Stats.P50)))
			p99 = append(p99, fmt.Sprintf("%.1f,%.1f", x, c.y(s.Stats.P99)))
			// The whole range of the samples, as a thin grey line.
			fmt.Fprintf(&c.b, `<line x1="%.1f" x2="%.1f" y1="%.1f" y2="%.1f" stroke="#b5b5b5" stroke-width="2"/>`+"\n", x, x, c.y(s.Stats.Min), c.y(s.Stats.Max))
			c.text(x, float64(height-bottom)+18, "middle", ink, 12, fmt.Sprint(s.Pods))
		}
		fmt.Fprintf(&c.b, `<polyline points="%s" fill="none" stroke="%s" stroke-width="2"/>`+"\n", strings.Join(p50, " "), blue)
		fmt.Fprintf(&c.b, `<polyline points="%s" fill="none" stroke="%s" stroke-width="2" stroke-dasharray="6 4"/>`+"\n", strings.Join(p99, " "), orange)
		for i, s := range p.Sizes {
			x := float64(left) + slot*(float64(i)+0.5)
			fmt.Fprintf(&c.b, `<circle cx="%.1f" cy="%.1f" r="5" fill="%s" stroke="#fff" stroke-width="2"/>`+"\n", x, c.y(s.Stats.P50), blue)
			fmt.Fprintf(&c.b, `<rect x="%.1f" y="%.1f" width="10" height="10" fill="%s" stroke="#fff" stroke-width="2"/>`+"\n", x-5, c.y(s.Stats.P99)-5, orange)
			c.text(x+9, c.y(s.Stats.P50)+15, "start", ink, 12, trim(s.Stats.P50))
			c.text(x+9, c.y(s.Stats.P99)-8, "start", ink, 12, trim(s.Stats.P99))
		}
		c.text(float64(left+width-right)/2, float64(height)-14, "middle", muted, 12, "pods in the fleet (each with its own agent)")
		lx := float64(left)
		fmt.Fprintf(&c.b, `<circle cx="%.1f" cy="68" r="5" fill="%s"/><rect x="%.1f" y="63" width="10" height="10" fill="%s"/><line x1="%.1f" x2="%.1f" y1="61" y2="75" stroke="#b5b5b5" stroke-width="2"/>`+"\n", lx+6, blue, lx+140, orange, lx+320, lx+320)
		c.text(lx+18, 72, "start", ink, 12, "median (p50)")
		c.text(lx+158, 72, "start", ink, 12, "p99 (dashed line)")
		c.text(lx+332, 72, "start", ink, 12, "fastest to slowest change")
		c.save("propagation.svg")
	}

	var pp PropagationResult
	if load("push-vs-pull.json", &pp) && len(pp.Sizes) > 0 {
		var groups []string
		var values [][]float64
		var notes [][]string
		top := 0.0
		for _, s := range pp.Sizes {
			g := slices.Index(groups, fmt.Sprint(s.Pods))
			if g < 0 {
				g = len(groups)
				groups, values, notes = append(groups, fmt.Sprint(s.Pods)), append(values, []float64{0, 0}), append(notes, []string{"", ""})
			}
			i := 0
			if s.Mode == "push" {
				i = 1
			}
			values[g][i], notes[g][i] = s.Stats.P50, fmt.Sprintf("%.2f s", s.Stats.P50)
			top = max(top, s.Stats.P50)
		}
		c := newChart("Time for a change to reach every pod: pull and push",
			fmt.Sprintf("median of %d changes per fleet size and mode; one-node kind cluster, %s, Docker with %.1f GB", pp.Sizes[0].Changes, strings.Split(pp.Meta.Machine, ",")[0], pp.Meta.DockerMemGB),
			"seconds", float64(int(top/4)+1)*4, 4)
		c.bars("pods in the fleet (each with its own agent)", groups, []string{"pull: a poll every 10 seconds", "push: -stream (hatched)"}, values, notes)
		c.save("push-vs-pull.svg")
	}

	var q QueriesResult
	if load("queries.json", &q) {
		for _, changing := range []bool{false, true} {
			var groups []string
			var values [][]float64
			for _, r := range q.Runs {
				// The cursor does not change the query count (see the JSON), so
				// the chart shows the runs with the cursor: cache off and on.
				if r.Changes != changing || !r.Cursor {
					continue
				}
				if !r.Cache {
					groups = append(groups, fmt.Sprint(r.Agents))
					values = append(values, []float64{r.QueriesPerPoll, 0})
				} else {
					values[len(values)-1][1] = r.QueriesPerPoll
				}
			}
			name, what := "queries-steady.svg", "no config changes during the run"
			if changing {
				name, what = "queries-changing.svg", "one config change every 10 seconds"
			}
			c := newChart("Database queries per poll, with and without the feed cache",
				fmt.Sprintf("%s; %d-second runs; simulated agents, real server code, real Postgres", what, q.Runs[0].Seconds),
				"SQL statements per poll", 1.2, 6)
			c.bars("simulated agents polling every 10 seconds", groups, []string{"no cache", "2-second cache (hatched)"}, values, nil)
			c.save(name)
		}
	}

	var s StartupResult
	if load("startup.json", &s) {
		groups := []string{"server up", "server down"}
		values := [][]float64{{0, 0}, {0, 0}}
		notes := [][]string{{"", ""}, {"", ""}}
		top := 0.0
		var counts []string // pods behind each median, in the order of the runs
		for _, r := range s.Runs {
			g, i := 0, 0
			if !r.ServerUp {
				g = 1
			}
			if !r.Snapshot {
				i = 1
			}
			if r.PodStats == nil {
				notes[g][i] = "not Ready"
				continue
			}
			values[g][i] = r.PodStats.P50
			notes[g][i] = fmt.Sprintf("%s s", trim(r.PodStats.P50))
			counts = append(counts, fmt.Sprint(r.PodStats.N))
			top = max(top, r.PodStats.P50)
		}
		c := newChart("Time for a new pod to become Ready",
			fmt.Sprintf("median of %s pods, started one at a time; without the snapshot and the server, not Ready after 60 s", strings.Join(counts, ", ")),
			"seconds", float64(int(top/2)+1)*2, 4)
		c.bars("", groups, []string{"with the snapshot", "without (hatched)"}, values, notes)
		c.save("startup.svg")
	}
}

// summary writes the results as Markdown tables, so the tables in the README
// can be copied from a file a script made instead of being typed by hand.
func summary() {
	var b strings.Builder
	b.WriteString("<!-- Written by `go run ./bench plot` from the JSON files beside it. Do not edit. -->\n")

	var p PropagationResult
	if load("propagation.json", &p) {
		fmt.Fprintf(&b, "\n### Propagation ([propagation.json](propagation.json), %s)\n\n", p.Meta.Date[:10])
		b.WriteString("| Pods in the fleet | Changes timed | Fastest | Median (p50) | p90 | p99 | Slowest |\n|---:|---:|---:|---:|---:|---:|---:|\n")
		for _, s := range p.Sizes {
			fmt.Fprintf(&b, "| %d | %d | %.2f s | %.2f s | %.2f s | %.2f s | %.2f s |\n", s.Pods, s.Stats.N, s.Stats.Min, s.Stats.P50, s.Stats.P90, s.Stats.P99, s.Stats.Max)
		}
		fmt.Fprintf(&b, "\nLargest fleet: %s.\n", p.Stopped)
	}

	var pp PropagationResult
	if load("push-vs-pull.json", &pp) {
		fmt.Fprintf(&b, "\n### Push against pull ([push-vs-pull.json](push-vs-pull.json), %s)\n\n", pp.Meta.Date[:10])
		b.WriteString("Time for a change to reach every pod. \"From sending\" starts the clock just before the change is sent instead of when the server has answered.\n\n")
		b.WriteString("| Pods in the fleet | Mode | Changes timed | Fastest | Median (p50) | p90 | Slowest | Median from sending | Slowest from sending |\n|---:|---|---:|---:|---:|---:|---:|---:|---:|\n")
		for _, s := range pp.Sizes {
			fmt.Fprintf(&b, "| %d | %s | %d | %.2f s | %.2f s | %.2f s | %.2f s |", s.Pods, s.Mode, s.Stats.N, s.Stats.Min, s.Stats.P50, s.Stats.P90, s.Stats.Max)
			if s.FromSendStats != nil {
				fmt.Fprintf(&b, " %.2f s | %.2f s |\n", s.FromSendStats.P50, s.FromSendStats.Max)
			} else {
				b.WriteString(" | |\n")
			}
		}
		b.WriteString("\nWhat each mode costs the server. An idle minute has no change. Per change is a minute with changes less the idle minute, divided by the changes.\n\n")
		b.WriteString("| Pods in the fleet | Mode | Streams open | TCP connections open | SQL statements, idle minute | Feed requests, idle minute | SQL statements per change | Feed requests per change |\n|---:|---|---:|---:|---:|---:|---:|---:|\n")
		for _, s := range pp.Sizes {
			if c := s.Cost; c != nil {
				fmt.Fprintf(&b, "| %d | %s | %d | %d | %d | %d | %s | %s |\n", s.Pods, s.Mode, c.StreamsOpen, c.ConnectionsOpen, c.IdleStatements, c.IdleRequests, trim(c.StatementsPerChange), trim(c.RequestsPerChange))
			}
		}
		fmt.Fprintf(&b, "\nLargest fleet: %s.\n", pp.Stopped)
	}

	var q QueriesResult
	if load("queries.json", &q) {
		fmt.Fprintf(&b, "\n### Database queries per poll ([queries.json](queries.json), %s)\n\n", q.Meta.Date[:10])
		b.WriteString("| Workload | Simulated agents | Feed cache | Cursor | Polls | SQL statements | Statements per poll | Versions returned per poll |\n|---|---:|---|---|---:|---:|---:|---:|\n")
		word := map[bool]string{true: "yes", false: "no"}
		for _, r := range q.Runs {
			workload := "no changes"
			if r.Changes {
				workload = "a change every 10 s"
			}
			fmt.Fprintf(&b, "| %s | %d | %s | %s | %d | %d | %s | %s |\n", workload, r.Agents, word[r.Cache], word[r.Cursor], r.Polls, r.Queries, trim3(r.QueriesPerPoll), trim(r.VersionsPerPoll))
		}
	}

	var s StartupResult
	if load("startup.json", &s) {
		fmt.Fprintf(&b, "\n### Pod start time ([startup.json](startup.json), %s)\n\n", s.Meta.Date[:10])
		fmt.Fprintf(&b, "A new agent without a snapshot is sent %d versions by the feed; the snapshot holds %d.\n\n", s.FeedVersions, s.SnapshotVersions)
		b.WriteString("| Server | Snapshot | Pods started | Pod Ready: fastest | median | slowest | Agent has configs: fastest | median | slowest | Configs came from |\n|---|---|---:|---:|---:|---:|---:|---:|---:|---|\n")
		word := map[bool]string{true: "up", false: "down"}
		with := map[bool]string{true: "yes", false: "no"}
		for _, r := range s.Runs {
			if r.PodStats == nil {
				fmt.Fprintf(&b, "| %s | %s | %d | not Ready after 60 s | | | | | | nowhere |\n", word[r.ServerUp], with[r.Snapshot], r.Pods)
				continue
			}
			fmt.Fprintf(&b, "| %s | %s | %d | %.2f s | %.2f s | %.2f s | %.1f ms | %.1f ms | %.1f ms | %s |\n", word[r.ServerUp], with[r.Snapshot], r.PodStats.N,
				r.PodStats.Min, r.PodStats.P50, r.PodStats.Max, r.AgentStats.Min, r.AgentStats.P50, r.AgentStats.Max, r.From)
		}
	}

	var st StoresResult
	if load("stores.json", &st) {
		fmt.Fprintf(&b, "\n### Local stores ([stores.json](stores.json), %s)\n\n", st.Meta.Date[:10])
		fmt.Fprintf(&b, "Each cell is the median, with the fastest and the slowest in brackets. The store holds %s configs.\n\n", comma(st.Configs))
		b.WriteString("| Store | Apply 1 version | Apply 100 versions | Load 10,000 versions into a new store | Batches timed |\n|---|---:|---:|---:|---|\n")
		spread := func(s Stats, unit string, places int) string {
			return fmt.Sprintf("%.*f %s (%.*f to %.*f)", places, s.P50, unit, places, s.Min, places, s.Max)
		}
		for _, r := range st.Stores {
			fmt.Fprintf(&b, "| %s |", r.Store)
			var n []string
			for _, a := range r.Apply {
				fmt.Fprintf(&b, " %s |", spread(a.Stats, "ms", 2))
				n = append(n, fmt.Sprint(a.Stats.N))
			}
			fmt.Fprintf(&b, " %s |\n", strings.Join(n, ", "))
		}
		b.WriteString("\n| Store | Read one config, store open | Open the store and read one config | Size after the load | Size after all writes | A second process can read while the agent writes |\n|---|---:|---:|---:|---:|---|\n")
		for _, r := range st.Stores {
			second := "no: opening it failed with \"" + r.CrossProcess.Error + "\""
			if r.CrossProcess.Works {
				second = fmt.Sprintf("yes; it sees a write %s later", spread(*r.CrossProcess.LagStats, "µs", 0))
			}
			fmt.Fprintf(&b, "| %s | %s | %s | %s KB | %s KB | %s |\n", r.Store, spread(r.WarmReadStats, "µs", 1), spread(r.ColdReadStats, "ms", 2),
				comma(int(r.BytesAfterLoad/1000)), comma(int(r.BytesAtEnd/1000)), second)
		}
		for _, r := range st.Stores {
			fmt.Fprintf(&b, "\n- **%s**: %s.", r.Store, r.Note)
		}
		b.WriteString("\n")
	}

	m := p.Meta
	if m.Date == "" {
		m = q.Meta
	}
	fmt.Fprintf(&b, "\nMachine: %s. %s, %.2f GB of memory for all containers. %s.\n", m.Machine, m.Docker, m.DockerMemGB, m.Kind)
	if err := os.WriteFile(results+"/summary.md", []byte(b.String()), 0o644); err != nil {
		log.Fatal(err)
	}
	log.Printf("wrote %s/summary.md", results)
}

// comma writes 12345 as 12,345.
func comma(n int) string {
	s := fmt.Sprint(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func trim3(v float64) string {
	return strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%.3f", v), "0"), ".")
}
