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

func TestQualifiedMaintenanceRequiresExplicitProjectPairAndThreeHealthEndpoints(t *testing.T) {
	target := func(env string) ReleaseTargetConfig {
		project := "example-stage"
		if env == "production" {
			project = "example"
		}
		return ReleaseTargetConfig{Project: project, Environment: env, Profile: "standard-core", HealthProfile: "standard-core", ComposeFile: "compose.yml", MigrationService: "api", MigrationArgs: []string{"migrate"}, HealthURLs: []string{"https://api.example.test/health", "https://web.example.test/health", "https://core.example.test/health"}, ImageRepositories: map[string]string{"api": "ghcr.io/example/api", "web": "ghcr.io/example/web", "core": "ghcr.io/example/core"}, Maintenance: &ReleaseMaintenanceConfig{GuardCommand: "/opt/guard", BackupCommand: "/opt/backup", DatabaseService: "postgres", MigratorService: "migrate-once", WriterServices: []string{"api"}, Qualification: &MaintenanceQualification{ProductionTargetID: "example", StagingTargetID: "example-stage"}}}
	}
	for _, env := range []string{"staging", "production"} {
		p := target(env)
		cfg := ReleaseConfig{Enabled: true, AllowProduction: env == "production", ProductionBackupCommand: "/opt/production-backup", Targets: map[string]ReleaseTargetConfig{p.Project: p}}
		if err := validateReleaseConfig(cfg); err != nil {
			t.Fatal(err)
		}
		cfg.Targets = map[string]ReleaseTargetConfig{"alias": p}
		if validateReleaseConfig(cfg) == nil {
			t.Fatal("qualified target alias accepted")
		}
		cfg.Targets = map[string]ReleaseTargetConfig{p.Project: p}
		cfg.AllowProduction = false
		if env == "production" && validateReleaseConfig(cfg) == nil {
			t.Fatal("production kill switch ignored")
		}
	}
	for name, change := range map[string]func(*ReleaseTargetConfig){
		"same project":          func(p *ReleaseTargetConfig) { p.Maintenance.Qualification.StagingTargetID = p.Project },
		"unenrolled":            func(p *ReleaseTargetConfig) { p.Maintenance.Qualification = nil },
		"unrelated name":        func(p *ReleaseTargetConfig) { p.Project = "other" },
		"no core":               func(p *ReleaseTargetConfig) { p.ImageRepositories["core"] = "" },
		"shared repository":     func(p *ReleaseTargetConfig) { p.ImageRepositories["core"] = p.ImageRepositories["web"] },
		"shared health":         func(p *ReleaseTargetConfig) { p.HealthURLs[2] = p.HealthURLs[1] },
		"partial health":        func(p *ReleaseTargetConfig) { p.HealthURLs = p.HealthURLs[:2] },
		"insecure health":       func(p *ReleaseTargetConfig) { p.HealthURLs[1] = "http://web.example.test/" },
		"wrong migrator source": func(p *ReleaseTargetConfig) { p.MigrationService = "web" },
	} {
		t.Run(name, func(t *testing.T) {
			p := target("production")
			change(&p)
			if p.ValidateMaintenance() == nil {
				t.Fatal("unsafe qualification accepted")
			}
		})
	}
}
