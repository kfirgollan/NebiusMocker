package api

import (
	"strconv"

	"github.com/kfirgollan/NebiusMocker/services/logging/domain"
)

// envelope is Loki's response wrapper.
type envelope struct {
	Status string `json:"status"`
	Data   any    `json:"data"`
}

// streamsData is the data of a log query ("resultType": "streams").
type streamsData struct {
	ResultType string       `json:"resultType"`
	Result     []streamView `json:"result"`
	Stats      struct{}     `json:"stats"`
}

type streamView struct {
	Stream map[string]string `json:"stream"`
	// Values are [nanosecond timestamp, line] pairs.
	Values [][2]string `json:"values"`
}

func streamsView(streams []domain.Stream) envelope {
	result := make([]streamView, 0, len(streams))
	for _, s := range streams {
		v := streamView{Stream: s.Labels, Values: make([][2]string, 0, len(s.Entries))}
		for _, e := range s.Entries {
			v.Values = append(v.Values, [2]string{strconv.FormatInt(e.Time.UnixNano(), 10), e.Line})
		}
		result = append(result, v)
	}
	return envelope{Status: "success", Data: streamsData{ResultType: "streams", Result: result}}
}

// listView wraps label names or values; a nil list renders as [].
func listView(items []string) envelope {
	if items == nil {
		items = []string{}
	}
	return envelope{Status: "success", Data: items}
}
