package hubui

import (
	"cmp"
	"slices"

	"github.com/nsgo-dev/nsgo/core"
)

// The watch contract limits each task to four declared predecessors.
// Keep the metadata comparable so unrelated stream updates stay out of the graph.
type workflowNode struct {
	workflow, node, title string
	order                 int
	deps                  [4]string
	invalid               bool
}

func workflowMetadata(link Object) workflowNode {
	n := workflowNode{workflow: str(link, "workflow"), node: str(link, "node"), title: str(link, "title"), order: int(number(link, "order"))}
	switch deps := link["dependsOn"].(type) {
	case nil:
	case []string:
		n.invalid = len(deps) > len(n.deps) || slices.Contains(deps, "")
		copy(n.deps[:], deps)
	case []any:
		if len(deps) > len(n.deps) {
			n.invalid = true
			break
		}
		for i, v := range deps {
			n.deps[i], _ = v.(string)
			if n.deps[i] == "" {
				n.invalid = true
			}
		}
	default:
		n.invalid = true
	}
	return n
}

type workflowGroup struct {
	key   string
	cards []delegationCard
}

// Unscheduled cards keep their original placement, even when the parent
// creates more than one in the same turn. Only a workflow defines a graph.
func groupDelegations(cards []delegationCard) []workflowGroup {
	var groups []workflowGroup
	byID := map[string]int{}
	for _, c := range cards {
		key := "task:" + c.id
		if c.workflow != "" {
			key = "workflow:" + c.workflow
		}
		i, found := byID[key]
		if !found {
			i = len(groups)
			byID[key] = i
			groups = append(groups, workflowGroup{key: key})
		}
		groups[i].cards = append(groups[i].cards, c)
	}
	for _, g := range groups {
		slices.SortStableFunc(g.cards, func(a, b delegationCard) int {
			return cmp.Or(cmp.Compare(a.order, b.order), cmp.Compare(a.node, b.node))
		})
	}
	return groups
}

type workflowLayout struct {
	size, card core.Size
	positions  []core.Point
	edges      []workflowEdge
	vertical   bool
}

type workflowEdge struct {
	from, to int
	points   []core.Point
}

// Group tasks into stages by the longest path to each one. Rows and columns
// within a stage follow the original plan, regardless of completion order.
func workflowStages(nodes []workflowNode) ([][]int, []int, []workflowEdge) {
	index := map[string]int{}
	for i, n := range nodes {
		if _, dup := index[n.node]; dup || n.invalid || n.node == "" {
			return nil, nil, nil
		}
		index[n.node] = i
	}
	done := make([]bool, len(nodes))
	stage := make([]int, len(nodes))
	var layers [][]int
	var edges []workflowEdge
	for remaining := len(nodes); remaining > 0; {
		before := remaining
		for i, n := range nodes {
			if done[i] {
				continue
			}
			rank := 0
			for j, k := range n.deps {
				if k == "" {
					break
				}
				p, ok := index[k]
				if !ok || slices.Contains(n.deps[:j], k) {
					return nil, nil, nil
				}
				if !done[p] {
					rank = -1
					break
				}
				rank = max(rank, stage[p]+1)
			}
			if rank < 0 {
				continue
			}
			done[i] = true
			stage[i] = rank
			remaining--
			for _, k := range n.deps {
				if k == "" {
					break
				}
				edges = append(edges, workflowEdge{from: index[k], to: i})
			}
			if rank == len(layers) {
				layers = append(layers, nil)
			}
			layers[rank] = append(layers[rank], i)
		}
		if before == remaining {
			return nil, nil, nil
		}
	}
	for _, layer := range layers {
		slices.Sort(layer)
	}
	return layers, stage, edges
}

// Compute once in flow/cross coordinates, transposing the final geometry for
// narrow panes. A skipped stage gets a dedicated lane outside every card.
// Each origin owns one fork track, and a simple join shares one merge track.
func layoutWorkflow(nodes []workflowNode, available core.Points) workflowLayout {
	layers, stage, edges := workflowStages(nodes)
	if len(layers) == 0 {
		return workflowLayout{}
	}
	vertical := available < 530
	maxRows := 1
	for _, l := range layers {
		maxRows = max(maxRows, len(l))
	}
	tracks := make([]int, len(layers))
	incoming := make([]int, len(nodes))
	outgoing := make([]int, len(nodes))
	landing := make([]int, len(edges))
	lanes := make([]int, len(edges))
	laneCount := 0
	for i, e := range edges {
		incoming[e.to]++
		a, b := stage[e.from], stage[e.to]
		if outgoing[e.from] == 0 {
			tracks[a]++
			outgoing[e.from] = tracks[a]
		}
		if b > a+1 {
			laneCount++
			lanes[i] = laneCount
			tracks[b-1]++
			landing[i] = tracks[b-1]
		}
	}
	const crossGap = 12
	const trackGap = 9
	const inset = 4
	// Independent work has no flow direction. Wrap it as a grid so many
	// simultaneous tasks do not form a one-card-wide column or a long strip.
	if len(edges) == 0 {
		columns := max(1, min(len(nodes), int((available-2*inset+crossGap)/(136+crossGap))))
		rows := (len(nodes) + columns - 1) / columns
		w := max(124, min(190, (available-2*inset+crossGap)/core.Points(columns)-crossGap))
		layout := workflowLayout{card: core.Size{Width: w, Height: 78}, size: core.Size{Width: 2*inset + core.Points(columns)*(w+crossGap) - crossGap, Height: 2*inset + core.Points(rows)*(78+crossGap) - crossGap}}
		for i := range nodes {
			layout.positions = append(layout.positions, core.Point{X: inset + core.Points(i%columns)*(w+crossGap), Y: inset + core.Points(i/columns)*(78+crossGap)})
		}
		return layout
	}
	var primary, cross, totalGap core.Points
	gaps := make([]core.Points, len(layers))
	for i, n := range tracks {
		if n > 0 {
			gaps[i] = 34 + trackGap*core.Points(n-1)
			totalGap += gaps[i]
		}
	}
	laneSpace := core.Points(laneCount) * trackGap
	if laneCount > 0 {
		laneSpace += 4
	}
	point := func(p, c core.Points) core.Point {
		if vertical {
			return core.Point{X: c, Y: p}
		}
		return core.Point{X: p, Y: c}
	}
	size := func(p, c core.Points) core.Size {
		v := point(p, c)
		return core.Size{Width: v.X, Height: v.Y}
	}
	if vertical {
		primary = 78
		cross = max(124, min(190, (available-2*inset-laneSpace-crossGap*core.Points(maxRows-1))/core.Points(maxRows)))
	} else {
		primary = max(144, min(190, (available-2*inset-totalGap)/core.Points(len(layers))))
		cross = 78
	}
	span := core.Points(maxRows)*(cross+crossGap) - crossGap
	flow, crossAt := make([]core.Points, len(layers)), make([]core.Points, len(nodes))
	graph := workflowLayout{card: size(primary, cross), positions: make([]core.Point, len(nodes)), edges: edges, vertical: vertical}
	pos := core.Points(inset)
	for rank, layer := range layers {
		flow[rank] = pos
		offset := core.Points(inset) + core.Points(maxRows-len(layer))*(cross+crossGap)/2
		for j, i := range layer {
			c := offset + core.Points(j)*(cross+crossGap)
			crossAt[i] = c + cross/2
			graph.positions[i] = point(pos, c)
		}
		pos += primary + gaps[rank]
	}
	graph.size = size(pos+inset, span+2*inset+laneSpace)
	ports := make([]int, len(nodes))
	for i, e := range edges {
		a, b := stage[e.from], stage[e.to]
		start, end := flow[a]+primary, flow[b]-3
		s, t := crossAt[e.from], crossAt[e.to]
		x := start + 17 + core.Points(outgoing[e.from]-1)*trackGap
		join := len(layers[b]) == 1 && incoming[e.to] == len(layers[a]) && b == a+1 && laneCount == 0
		if join {
			x = start + gaps[a]/2
		} else {
			t += core.Points(2*ports[e.to]+1-incoming[e.to]) * 5
		}
		ports[e.to]++
		path := []core.Point{point(start, s), point(x, s)}
		if lanes[i] > 0 {
			outer := span + inset + 4 + core.Points(lanes[i])*trackGap
			y := flow[b-1] + primary + 17 + core.Points(landing[i]-1)*trackGap
			path = append(path, point(x, outer), point(y, outer))
			x = y
		}
		graph.edges[i].points = append(path, point(x, t), point(end, t))
	}
	return graph
}
