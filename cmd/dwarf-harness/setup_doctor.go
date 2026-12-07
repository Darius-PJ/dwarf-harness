package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/Darius-PJ/dwarf-harness/internal/core/host"
	"github.com/Darius-PJ/dwarf-harness/internal/core/setup"
	"github.com/Darius-PJ/dwarf-harness/internal/core/terminal"
)

func runDoctor(directory string, asJSON bool, out io.Writer) int {
	probe, err := host.Probe(directory)
	var report setup.DoctorReport
	if err != nil {
		code := "host_probe_failed"
		var failure *host.ConnectionFailure
		if errors.As(err, &failure) {
			switch failure.Code {
			case "unauthorized", "incompatible", "busy", "wrong_colony", "protocol_error":
				code = failure.Code
			}
			if !asJSON {
				terminal.WriteHostCause(out, code)
			}
		}
		report = setup.DoctorUnavailable(code)
	} else if probe.Kind == "host" {
		report = setup.DoctorUnavailable("host_running")
	} else if probe.Kind == "non_host_holder" {
		report = setup.DoctorUnavailable("colony_in_use")
	} else {
		report = setup.Doctor(context.Background(), directory, time.Now())
	}
	if asJSON {
		err = json.NewEncoder(out).Encode(report)
	} else {
		for _, finding := range report.Findings {
			values := ""
			if finding.Revision != 0 {
				values += fmt.Sprintf(" revision=%d", finding.Revision)
			}
			if finding.RecordSHA256 != [32]byte{} {
				values += " record_sha256=" + finding.RecordSHA256.String()
			}
			if finding.Capacity != nil {
				raw, _ := json.Marshal(finding.Capacity)
				values += " capacity=" + string(raw)
			}
			if finding.Spend != nil {
				raw, _ := json.Marshal(finding.Spend)
				values += " spend=" + string(raw)
			}
			if finding.Prerequisite != "" {
				values += " prerequisite=" + finding.Prerequisite
			}
			if _, err = fmt.Fprintf(out, "section=%d target=%s/%s code=%s severity=%s member=%s fix=%q%s\n", finding.Section, finding.TargetKind, finding.TargetID, finding.Code, finding.Severity, finding.Member, finding.FixCommand, values); err != nil {
				break
			}
		}
		if err == nil {
			_, err = fmt.Fprintf(out, "%s: setup prerequisites checked; no checks or model requests executed\n", report.Status)
		}
	}
	if err != nil || report.Status != "sound" {
		return 1
	}
	return 0
}
