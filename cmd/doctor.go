package cmd

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"
	"github.com/zhongtait/gh-account/internal/doctor"
	"github.com/zhongtait/gh-account/internal/terminal"
)

func (app *application) newDoctorCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Diagnose gha environment and configuration",
		RunE: func(cmd *cobra.Command, args []string) error {
			report := doctor.Runner{
				Store:  app.deps.Store,
				Git:    app.deps.Git,
				GitHub: app.deps.GitHub,
			}.Run(commandContext(cmd))

			if asJSON {
				result := struct {
					Healthy bool           `json:"healthy"`
					Checks  []doctor.Check `json:"checks"`
				}{report.Healthy(), report.Checks}
				if err := json.NewEncoder(app.deps.Stdout).Encode(result); err != nil {
					return err
				}
				if !result.Healthy {
					return &ExitError{Code: 1}
				}
				return nil
			}
			for _, check := range report.Checks {
				if check.OK {
					terminal.Success(app.deps.Stdout, "%s", check.Message)
				} else {
					terminal.Error(app.deps.Stdout, "%s", check.Message)
				}
			}

			if !report.Healthy() {
				return fmt.Errorf("environment checks failed; see output above")
			}
			terminal.Success(app.deps.Stdout, "Everything looks good.")
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "write machine-readable JSON")
	return cmd
}
