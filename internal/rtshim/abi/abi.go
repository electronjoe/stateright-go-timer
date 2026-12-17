package abi

// FuncPCABIInternal is a minimal shim for Go runtime's internal/abi.FuncPCABIInternal,
// referenced only inside the raceenabled branch of runtime/time.go (disabled here).
func FuncPCABIInternal(f any) uintptr {
	return 0
}
