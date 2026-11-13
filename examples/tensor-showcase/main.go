package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/tensor"
)

func runDemo() (float64, float64, error) {
	layer, err := tensor.NewLinearLayer(2, 1)
	if err != nil {
		return 0, 0, err
	}
	x, _ := tensor.New([]int{2, 2}, []float64{1, 2, 3, 4}, false)
	y, _ := tensor.New([]int{2, 1}, []float64{5, 11}, false)
	opt := tensor.NewAdamW(layer.Parameters(), 0.1, 0)

	var firstLoss, lastLoss float64
	for i := 0; i < 60; i++ {
		opt.ZeroGrad()
		pred, err := layer.Forward(x)
		if err != nil {
			return 0, 0, err
		}
		loss, err := tensor.MSELoss(pred, y)
		if err != nil {
			return 0, 0, err
		}
		if i == 0 {
			firstLoss = loss.Data[0]
		}
		lastLoss = loss.Data[0]
		loss.Backward()
		opt.Step()
	}
	return firstLoss, lastLoss, nil
}

func main() {
	first, last, err := runDemo()
	if err != nil {
		panic(err)
	}
	fmt.Printf("Tensor Autograd initial=%.4f final=%.4f\n", first, last)
}
