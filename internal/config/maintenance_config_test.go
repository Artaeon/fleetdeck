package config

import "testing"

func TestMaintenanceTargetEnrollment(t *testing.T) {
	target := func() ReleaseTargetConfig {
		return ReleaseTargetConfig{
			Project: "sample", Environment: "staging", Profile: "standard", ComposeFile: "compose.yml",
			MigrationService: "api", MigrationArgs: []string{"migrate"}, HealthProfile: "internal", HealthURLs: []string{"https://example.test/health"},
			ImageRepositories: map[string]string{"api": "registry.example.test/app"},
			Maintenance:       &ReleaseMaintenanceConfig{GuardCommand: "/opt/guard", BackupCommand: "/opt/backup", DatabaseService: "db", MigratorService: "migrate", WriterServices: []string{"api"}},
		}
	}
	valid := target()
	if err := valid.ValidateMaintenance(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*ReleaseTargetConfig){
		"production":            func(p *ReleaseTargetConfig) { p.Environment = "production" },
		"guard relative":        func(p *ReleaseTargetConfig) { p.Maintenance.GuardCommand = "guard" },
		"provider shared":       func(p *ReleaseTargetConfig) { p.Maintenance.BackupCommand = p.Maintenance.GuardCommand },
		"unlisted writer":       func(p *ReleaseTargetConfig) { p.Maintenance.WriterServices = []string{"extra"} },
		"duplicate writer":      func(p *ReleaseTargetConfig) { p.Maintenance.WriterServices = []string{"api", "api"} },
		"missing source writer": func(p *ReleaseTargetConfig) { p.MigrationService = "other" },
		"database in image set": func(p *ReleaseTargetConfig) { p.ImageRepositories["db"] = "registry.example.test/db" },
		"database migrator":     func(p *ReleaseTargetConfig) { p.Maintenance.MigratorService = "db" },
		"writer migrator":       func(p *ReleaseTargetConfig) { p.Maintenance.MigratorService = "api" },
	} {
		t.Run(name, func(t *testing.T) {
			p := target()
			change(&p)
			if p.ValidateMaintenance() == nil {
				t.Fatal("invalid enrollment accepted")
			}
		})
	}
	other := target()
	other.Maintenance = nil
	if err := validateReleaseConfig(ReleaseConfig{Enabled: true, Targets: map[string]ReleaseTargetConfig{"one": valid, "two": other}}); err == nil {
		t.Fatal("target shares its Compose project")
	}
}
