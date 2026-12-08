package main

import (
	"cmp"
	"maps"
	"slices"
	"strconv"
)

// mergeFrames joins the frames of one query that hold one series each, as Explore's table view
// does: timeseries-multi becomes one table with a column per series, numeric-multi one table
// with a row per series. Other frames stay as they are.
func mergeFrames(frames []frame) []frame {
	if len(frames) < 2 {
		return frames
	}
	typ := frames[0].Schema.Meta.Type
	merge := map[string]func([]frame) (frame, bool){
		"timeseries-multi": joinByTime,
		"numeric-multi":    stackRows,
	}[typ]
	for _, f := range frames {
		if merge == nil || f.Schema.Meta.Type != typ || !f.wellFormed() {
			return frames
		}
	}
	merged, ok := merge(frames)
	if !ok {
		return frames
	}
	merged.Schema.Meta.Type = typ
	// Each series often carries the same remark; print it once.
	for _, f := range frames {
		for _, n := range f.Schema.Meta.Notices {
			if !slices.Contains(merged.Schema.Meta.Notices, n) {
				merged.Schema.Meta.Notices = append(merged.Schema.Meta.Notices, n)
			}
		}
	}
	return []frame{merged}
}

// joinByTime is an outer join on the time field: a row per distinct time, in order, and a column
// per other field of every frame; a series without a value at a time gets an empty cell.
func joinByTime(frames []frame) (frame, bool) {
	timeCols := make([]int, len(frames))
	distinct := map[string]any{}
	for i, f := range frames {
		timeCols[i] = slices.IndexFunc(f.Schema.Fields, func(fd field) bool { return fd.Type == "time" })
		if timeCols[i] < 0 {
			return frame{}, false
		}
		for _, v := range f.Data.Values[timeCols[i]] {
			distinct[cell(v)] = v
		}
	}
	times := slices.SortedFunc(maps.Values(distinct), func(a, b any) int { return cmp.Compare(epoch(a), epoch(b)) })
	rowOf := make(map[string]int, len(times))
	for r, v := range times {
		rowOf[cell(v)] = r
	}
	var out frame
	out.add(frames[0].Schema.Fields[timeCols[0]], times)
	for i, f := range frames {
		tc := f.Data.Values[timeCols[i]]
		for c, fd := range f.Schema.Fields {
			if c == timeCols[i] {
				continue
			}
			col := make([]any, len(times))
			for r, v := range f.Data.Values[c] {
				col[rowOf[cell(tc[r])]] = v
			}
			out.add(fd, col)
		}
	}
	return out, true
}

func epoch(v any) float64 {
	f, _ := strconv.ParseFloat(cell(v), 64)
	return f
}

// stackRows turns frames of one row each into a row per frame: the labels of its fields become
// columns, followed by its fields by name.
func stackRows(frames []frame) (frame, bool) {
	labelSet := map[string]bool{}
	var names []field
	for _, f := range frames {
		if f.rows() != 1 {
			return frame{}, false
		}
		for _, fd := range f.Schema.Fields {
			for k := range fd.Labels {
				labelSet[k] = true
			}
			if !slices.ContainsFunc(names, func(n field) bool { return n.Name == fd.Name }) {
				names = append(names, field{Name: fd.Name, Type: fd.Type})
			}
		}
	}
	var out frame
	for _, k := range slices.Sorted(maps.Keys(labelSet)) {
		col := make([]any, len(frames))
		for r, f := range frames {
			col[r] = f.label(k)
		}
		out.add(field{Name: k, Type: "string"}, col)
	}
	for _, n := range names {
		col := make([]any, len(frames))
		for r, f := range frames {
			if c := slices.IndexFunc(f.Schema.Fields, func(fd field) bool { return fd.Name == n.Name }); c >= 0 {
				col[r] = f.Data.Values[c][0]
			}
		}
		out.add(n, col)
	}
	return out, true
}

// wellFormed: a column of values per field, all of the same length.
func (f frame) wellFormed() bool {
	if len(f.Data.Values) != len(f.Schema.Fields) {
		return false
	}
	for _, col := range f.Data.Values {
		if len(col) != f.rows() {
			return false
		}
	}
	return true
}

// label is the value of a label on any field of the frame, or nil.
func (f frame) label(key string) any {
	for _, fd := range f.Schema.Fields {
		if v, ok := fd.Labels[key]; ok {
			return v
		}
	}
	return nil
}

func (f *frame) add(fd field, values []any) {
	f.Schema.Fields = append(f.Schema.Fields, fd)
	f.Data.Values = append(f.Data.Values, values)
}
