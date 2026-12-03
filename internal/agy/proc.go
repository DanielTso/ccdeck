package agy

type agyProcess struct {
	PID  int
	Name string
}

type processFinder interface {
	Find() (agyProcess, bool)
}

type systemProcessFinder struct{}
