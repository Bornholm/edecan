package component

import (
	"reflect"
	"testing"
)

func TestGroupTools(t *testing.T) {
	tests := []struct {
		name  string
		tools []string
		want  []toolGroup
	}{
		{
			name:  "sans outil",
			tools: nil,
			want:  []toolGroup{},
		},
		{
			name:  "appels successifs au même outil",
			tools: []string{"search", "search", "search"},
			want:  []toolGroup{{Name: "search", Count: 3}},
		},
		{
			name:  "outils distincts",
			tools: []string{"search", "fetch"},
			want:  []toolGroup{{Name: "search", Count: 1}, {Name: "fetch", Count: 1}},
		},
		{
			// Les répétitions non adjacentes restent séparées pour préserver
			// l'ordre chronologique des appels.
			name:  "reprise d'un outil après un autre",
			tools: []string{"search", "search", "fetch", "search"},
			want: []toolGroup{
				{Name: "search", Count: 2},
				{Name: "fetch", Count: 1},
				{Name: "search", Count: 1},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := groupTools(tt.tools)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("groupTools(%v) = %v, attendu %v", tt.tools, got, tt.want)
			}
		})
	}
}
