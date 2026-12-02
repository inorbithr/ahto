package main

// Work adds 0..n-1. The probe test arms the line that adds i.
func Work(n int) int {
	total := 0
	for i := 0; i < n; i++ {
		total += i
	}
	return total
}
