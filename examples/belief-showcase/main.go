package main

import (
	"encoding/json"
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/belief"
)

func runShowcase() (belief.FusionResult, error) {
	return belief.FuseEvidence(belief.FusionRequest{
		Frame: []string{"hardware_fault", "network_partition", "software_bug"},
		Rule:  "dempster",
		Sources: [][]belief.FocalSet{
			{
				{Elements: []string{"hardware_fault", "network_partition"}, Mass: 0.55},
				{Elements: []string{"hardware_fault"}, Mass: 0.30},
				{Elements: []string{"hardware_fault", "network_partition", "software_bug"}, Mass: 0.15},
			},
			{
				{Elements: []string{"hardware_fault"}, Mass: 0.50},
				{Elements: []string{"network_partition", "software_bug"}, Mass: 0.30},
				{Elements: []string{"hardware_fault", "network_partition", "software_bug"}, Mass: 0.20},
			},
		},
		Queries: [][]string{
			{"hardware_fault"},
			{"network_partition"},
			{"hardware_fault", "network_partition"},
		},
	})
}

func main() {
	res, err := runShowcase()
	if err != nil {
		panic(err)
	}
	b, _ := json.MarshalIndent(res, "", "  ")
	fmt.Println(string(b))
}
