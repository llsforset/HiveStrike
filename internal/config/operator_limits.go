package config

import "errors"

// A command a model writes can take more than the engine can spare: memory
// enough to have the container killed, processes enough to fill the table, a
// file large enough to fill the disk. What one command may take is named
// here, and the runtime applies it to every command the model steers.

// OperatorLimitSettings is what one command of the model may take. Zero leaves
// that resource as it was; the whole block left out takes DefaultOperatorLimits.
type OperatorLimitSettings struct {
	// MemoryMB is the address space one command may map, in MiB.
	MemoryMB int `yaml:"memory_mb"`
	// Processes is how many processes the operator user may have at once.
	Processes int `yaml:"processes"`
	// FileMB is the largest file one command may write, in MiB.
	FileMB int `yaml:"file_mb"`
	// CPUSec is the processor time one command may use, in seconds.
	CPUSec int `yaml:"cpu_sec"`
}

// The block `operator_limits:` is merged over DefaultOperatorLimits value by value: a
// value the YAML leaves out is the default, and zero names no limit on that
// resource.

// DefaultOperatorLimits is what a command may take when the YAML says nothing.
// Four gigabytes is more than any tool of the arsenal needs and far from what
// fills a small host; 2048 processes covers concurrent operators, MCP servers, and
// multi-threaded scanners sharing the operator UID (RLIMIT_NPROC is per-UID on
// Linux); half a gigabyte is far more than a log and far less than a disk;
// two hours of processor time is longer than any tool of a stage runs.
func DefaultOperatorLimits() OperatorLimitSettings {
	return OperatorLimitSettings{MemoryMB: 4096, Processes: 2048, FileMB: 512, CPUSec: 2 * 3600}
}

// IsZero says whether nothing of the limits was named in the YAML.
func (b OperatorLimitSettings) IsZero() bool { return b == (OperatorLimitSettings{}) }

// validate refuses what cannot run under: a negative limit. A block named
// with every value zero is a choice, and means no limit at all.
func (b OperatorLimitSettings) validate() error {
	if b.MemoryMB < 0 || b.Processes < 0 || b.FileMB < 0 || b.CPUSec < 0 {
		return errors.New("operator_limits must not be negative")
	}
	return nil
}
