package backup

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// minValidDumpBytes is the smallest a real gzipped database dump can plausibly
// be. An empty-input gzip stream is only ~20-30 bytes, so any dump below this
// threshold is treated as a failed dump rather than a valid (empty) backup.
const minValidDumpBytes = 100

type composeFile struct {
	Services map[string]composeService `yaml:"services"`
}

type composeService struct {
	Image       string      `yaml:"image"`
	Environment interface{} `yaml:"environment"`
	Container   string      `yaml:"container_name"`
	Labels      interface{} `yaml:"labels"`
	Volumes     []yaml.Node `yaml:"volumes"`
}

func BackupDatabases(projectPath, backupDir string) ([]ComponentInfo, error) {
	dbDir := filepath.Join(backupDir, "databases")
	if err := os.MkdirAll(dbDir, 0700); err != nil {
		return nil, err
	}

	compose, err := parseComposeFile(projectPath)
	if err != nil {
		return nil, fmt.Errorf("reading database services: %w", err)
	}

	var components []ComponentInfo

	for serviceName, svc := range compose.Services {
		kind, err := DatabaseKind(svc.Image, svc.Labels)
		if err != nil {
			return nil, fmt.Errorf("database service %s: %w", serviceName, err)
		}
		if kind == "" {
			continue
		}
		containerName, envVars, err := databaseEnvironment(projectPath, serviceName)
		if err != nil {
			return nil, fmt.Errorf("database service %s: %w", serviceName, err)
		}

		switch kind {
		case "postgres":
			comp, err := dumpPostgres(containerName, serviceName, envVars, dbDir)
			if err != nil {
				return nil, fmt.Errorf("database service %s: %w", serviceName, err)
			}
			if comp != nil {
				components = append(components, *comp)
			}
		case "mysql", "mariadb":
			comp, err := dumpMySQL(containerName, serviceName, envVars, dbDir)
			if err != nil {
				return nil, fmt.Errorf("database service %s: %w", serviceName, err)
			}
			if comp != nil {
				components = append(components, *comp)
			}
		}
	}

	return components, nil
}

func dumpPostgres(containerName, serviceName string, envVars map[string]string, dbDir string) (*ComponentInfo, error) {
	user := envVars["POSTGRES_USER"]
	dbName := envVars["POSTGRES_DB"]
	if user == "" {
		user = "postgres"
	}
	if dbName == "" {
		dbName = user
	}

	if !dockerObjectName.MatchString(serviceName) {
		return nil, fmt.Errorf("invalid database service name")
	}
	dumpFile := filepath.Join(dbDir, serviceName+".sql.gz")
	complete := false
	defer func() {
		if !complete {
			_ = os.Remove(dumpFile)
		}
	}()

	// `set -o pipefail` is essential: without it, `pg_dump ... | gzip > file`
	// returns gzip's exit status, so a failing pg_dump (wrong container, auth
	// error, mid-stream failure) still lets gzip write a valid but EMPTY archive
	// and the command reports success — a silent empty backup that later passes
	// verification. pipefail makes the pipeline fail if pg_dump fails.
	cmd := exec.Command("bash", "-c",
		"umask 077; set -o pipefail; "+
			shellQuote("docker", "exec", containerName, "pg_dump", "--clean", "--if-exists", "-U", user, dbName)+
			" | gzip > "+shellQuote(dumpFile))

	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("pg_dump failed for %s: %s: %w", containerName, strings.TrimSpace(string(out)), err)
	}

	component, err := describeDatabaseDump(dumpFile, serviceName, "PostgreSQL")
	complete = err == nil
	return component, err
}

func dumpMySQL(containerName, serviceName string, envVars map[string]string, dbDir string) (*ComponentInfo, error) {
	password := envVars["MYSQL_ROOT_PASSWORD"]
	dbName := envVars["MYSQL_DATABASE"]
	if dbName == "" {
		dbName = envVars["MYSQL_DB"]
	}
	if dbName == "" {
		return nil, fmt.Errorf("no MySQL database name found")
	}

	if !dockerObjectName.MatchString(serviceName) {
		return nil, fmt.Errorf("invalid database service name")
	}
	dumpFile := filepath.Join(dbDir, serviceName+".sql.gz")
	complete := false
	defer func() {
		if !complete {
			_ = os.Remove(dumpFile)
		}
	}()

	// Pass the password through the environment rather than argv. `docker exec
	// -e MYSQL_PWD` without an `=value` tells docker to forward the variable
	// from the parent process, so the password never appears in `ps aux` or
	// in the Docker API call's CLI form. The previous `-p<password>` argv was
	// visible to every local user via /proc during the dump.
	// `set -o pipefail` so a failing mysqldump fails the whole pipeline instead
	// of gzip masking it with a valid empty archive (see dumpPostgres). The
	// --single-transaction flag takes a consistent InnoDB snapshot so the dump
	// is coherent even while the database is being written; --routines and
	// --triggers ensure stored programs are captured too.
	dumpCmd := "umask 077; set -o pipefail; docker exec"
	if password != "" {
		dumpCmd += " -e MYSQL_PWD"
	}
	dumpCmd += " " + shellQuote(containerName) + " mysqldump --single-transaction --routines --triggers -u root " + shellQuote(dbName) +
		" | gzip > " + shellQuote(dumpFile)

	cmd := exec.Command("bash", "-c", dumpCmd)
	if password != "" {
		cmd.Env = append(os.Environ(), "MYSQL_PWD="+password)
	}

	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("mysqldump failed for %s: %s: %w", containerName, strings.TrimSpace(string(out)), err)
	}

	component, err := describeDatabaseDump(dumpFile, serviceName, "MySQL")
	complete = err == nil
	return component, err
}

func describeDatabaseDump(path, service, engine string) (*ComponentInfo, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.Size() < minValidDumpBytes {
		return nil, fmt.Errorf("%s produced a suspiciously small dump (%d bytes)", service, info.Size())
	}
	digest, err := fileSHA256(path)
	if err != nil {
		return nil, fmt.Errorf("checksumming %s dump: %w", service, err)
	}
	return &ComponentInfo{
		Type:      "database",
		Name:      service + " (" + engine + ")",
		Path:      filepath.Join("databases", filepath.Base(path)),
		SizeBytes: info.Size(),
		Checksum:  digest,
	}, nil
}

// shellQuote safely quotes arguments for shell execution.
func shellQuote(args ...string) string {
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = "'" + strings.ReplaceAll(arg, "'", "'\"'\"'") + "'"
	}
	return strings.Join(quoted, " ")
}

func parseComposeFile(projectPath string) (*composeFile, error) {
	names := []string{"docker-compose.yml", "docker-compose.yaml", "compose.yml", "compose.yaml"}
	for _, name := range names {
		path := filepath.Join(projectPath, name)
		data, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", name, err)
		}
		var cf composeFile
		if err := yaml.Unmarshal(data, &cf); err != nil {
			return nil, fmt.Errorf("parsing %s: %w", name, err)
		}
		return &cf, nil
	}
	return nil, fmt.Errorf("no compose file found")
}

func loadEnvFile(projectPath string) map[string]string {
	envVars := make(map[string]string)
	f, err := os.Open(filepath.Join(projectPath, ".env"))
	if err != nil {
		return envVars
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) == 2 {
			envVars[parts[0]] = parts[1]
		}
	}
	return envVars
}
