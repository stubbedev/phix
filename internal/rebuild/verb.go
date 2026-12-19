package rebuild

import "fmt"

type Verb int

const (
	Switch Verb = iota + 1
	Boot
	Test
	Build
	DryBuild
	DryActivate
	BuildVM
	BuildVMWithBootloader
)

type output int

const (
	outputToplevel output = iota
	outputVM
	outputVMWithBootloader
)

var outputAttrs = [...]string{
	outputToplevel:         "config.system.build.toplevel",
	outputVM:               "config.system.build.vm",
	outputVMWithBootloader: "config.system.build.vmWithBootLoader",
}

const activatingStep = "Activating configuration"

type verbSpec struct {
	name        string
	summary     string
	android     bool
	output      output
	linksResult bool
	dryRun      bool
	activates   bool
	setsProfile bool
	step        string
	question    string
	done        func(generation int) string
}

func generationDone(format string) func(int) string {
	return func(generation int) string { return fmt.Sprintf(format, generation) }
}

func fixedDone(message string) func(int) string {
	return func(int) string { return message }
}

var verbSpecs = [...]verbSpec{
	Switch: {
		name:        "switch",
		summary:     "Build, show the closure diff, activate and make it the boot default",
		android:     true,
		activates:   true,
		setsProfile: true,
		step:        activatingStep,
		question:    "Activate this configuration and make it the boot default?",
		done:        generationDone("Switched to generation %d"),
	},
	Boot: {
		name:        "boot",
		summary:     "Build and make it the boot default without activating",
		activates:   true,
		setsProfile: true,
		step:        "Adding configuration to the bootloader",
		question:    "Make this configuration the boot default?",
		done:        generationDone("Generation %d boots next"),
	},
	Test: {
		name:      "test",
		summary:   "Build and activate without making it the boot default",
		activates: true,
		step:      activatingStep,
		question:  "Activate this configuration until the next reboot?",
		done:      fixedDone("Activated until the next reboot"),
	},
	Build: {
		name:        "build",
		summary:     "Build into ./result without activating",
		android:     true,
		linksResult: true,
	},
	DryBuild: {
		name:    "dry-build",
		summary: "Show what would be built or fetched",
		dryRun:  true,
	},
	DryActivate: {
		name:      "dry-activate",
		summary:   "Build and show what activation would change",
		activates: true,
		step:      "Showing what activation would change",
		question:  "Show what activating this configuration would change?",
		done:      fixedDone("Dry activation finished, nothing was changed"),
	},
	BuildVM: {
		name:        "build-vm",
		summary:     "Build a QEMU VM of the configuration",
		output:      outputVM,
		linksResult: true,
	},
	BuildVMWithBootloader: {
		name:        "build-vm-with-bootloader",
		summary:     "Build a QEMU VM that boots through the bootloader",
		output:      outputVMWithBootloader,
		linksResult: true,
	},
}

func (v Verb) spec() verbSpec { return verbSpecs[v] }

func Verbs() []Verb {
	out := make([]Verb, 0, len(verbSpecs)-1)
	for v := Switch; int(v) < len(verbSpecs); v++ {
		out = append(out, v)
	}
	return out
}

func androidVerbs() []string {
	var names []string
	for _, v := range Verbs() {
		if v.spec().android {
			names = append(names, v.String())
		}
	}
	return names
}

func (v Verb) String() string { return v.spec().name }

func (v Verb) Summary() string {
	s := v.spec()
	if s.android {
		return s.summary
	}
	return s.summary + " (NixOS)"
}

func (v Verb) Activates() bool { return v.spec().activates }

func (v Verb) ComparesClosures() bool {
	s := v.spec()
	return !s.dryRun && s.output == outputToplevel
}

func (v Verb) buildsVM() bool { return v.spec().output != outputToplevel }

func (v Verb) nixosAttr() string { return outputAttrs[v.spec().output] }
