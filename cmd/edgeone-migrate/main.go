package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/edgeone/blob"
	edgeonestate "github.com/OpenListTeam/OpenList/v4/internal/edgeone/state"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func main() {
	var (
		sqlitePath    string
		tablePrefix   string
		includeSearch bool
		overwrite     bool
		dryRun        bool
	)
	flag.StringVar(&sqlitePath, "sqlite", "", "path to the source OpenList/Alist SQLite database")
	flag.StringVar(&tablePrefix, "table-prefix", "x_", "source database table prefix")
	flag.BoolVar(&includeSearch, "include-search", false, "include the potentially large search_nodes table")
	flag.BoolVar(&overwrite, "overwrite", false, "replace a non-empty EdgeOne Blob database")
	flag.BoolVar(&dryRun, "dry-run", false, "validate and summarize the SQLite database without writing Blob")
	flag.Parse()

	if sqlitePath == "" {
		exitf("-sqlite is required")
	}
	source, err := gorm.Open(sqlite.Open("file:"+filepath.ToSlash(sqlitePath)+"?mode=ro"), &gorm.Config{
		NamingStrategy: schema.NamingStrategy{TablePrefix: tablePrefix},
	})
	if err != nil {
		exitf("open source SQLite database: %v", err)
	}
	var integrity string
	if err := source.Raw("PRAGMA integrity_check").Scan(&integrity).Error; err != nil {
		exitf("check source SQLite database: %v", err)
	}
	if integrity != "ok" {
		exitf("source SQLite integrity check failed: %s", integrity)
	}
	snapshot, err := readSnapshot(source, includeSearch)
	if err != nil {
		exitf("read source SQLite database: %v", err)
	}
	printSummary("Validated", snapshot)
	if dryRun {
		return
	}
	blobClient, err := blob.NewFromEnv()
	if err != nil {
		exitf("configure EdgeOne Blob: %v", err)
	}
	stateStore, err := edgeonestate.New(blobClient, edgeonestate.Config{
		ContentType: "application/octet-stream",
	})
	if err != nil {
		exitf("configure EdgeOne state store: %v", err)
	}
	if err := db.InitEdgeOne(stateStore); err != nil {
		exitf("initialize EdgeOne Blob database: %v", err)
	}
	if err := db.ImportEdgeOneSnapshot(snapshot, overwrite); err != nil {
		exitf("import EdgeOne Blob database: %v", err)
	}
	printSummary("Imported", snapshot)
}

func printSummary(action string, snapshot db.EdgeOneSnapshot) {
	drivers := make(map[string]struct{})
	for _, storage := range snapshot.Storages {
		drivers[storage.Driver] = struct{}{}
	}
	driverNames := make([]string, 0, len(drivers))
	for driver := range drivers {
		driverNames = append(driverNames, driver)
	}
	slices.Sort(driverNames)
	fmt.Printf("%s users=%d storages=%d settings=%d metas=%d shares=%d ssh_keys=%d tasks=%d search_nodes=%d drivers=%s\n",
		action,
		len(snapshot.Users), len(snapshot.Storages), len(snapshot.Settings), len(snapshot.Metas),
		len(snapshot.Sharings), len(snapshot.SSHKeys), len(snapshot.Tasks), len(snapshot.SearchNodes), strings.Join(driverNames, ","))
}

func readSnapshot(source *gorm.DB, includeSearch bool) (db.EdgeOneSnapshot, error) {
	var snapshot db.EdgeOneSnapshot
	queries := []struct {
		name     string
		target   any
		required bool
	}{
		{"storages", &snapshot.Storages, true},
		{"users", &snapshot.Users, true},
		{"metas", &snapshot.Metas, false},
		{"settings", &snapshot.Settings, true},
		{"tasks", &snapshot.Tasks, false},
		{"ssh keys", &snapshot.SSHKeys, false},
		{"sharings", &snapshot.Sharings, false},
	}
	for _, query := range queries {
		if !source.Migrator().HasTable(query.target) {
			if query.required {
				return snapshot, fmt.Errorf("required table %s is missing", query.name)
			}
			fmt.Fprintf(os.Stderr, "Skipping missing optional table: %s\n", query.name)
			continue
		}
		if err := source.Find(query.target).Error; err != nil {
			return snapshot, fmt.Errorf("%s: %w", query.name, err)
		}
	}
	if includeSearch {
		if !source.Migrator().HasTable(&snapshot.SearchNodes) {
			fmt.Fprintln(os.Stderr, "Skipping missing optional table: search nodes")
		} else if err := source.Find(&snapshot.SearchNodes).Error; err != nil {
			return snapshot, fmt.Errorf("search nodes: %w", err)
		}
	}
	return snapshot, nil
}

func exitf(format string, values ...any) {
	_, _ = fmt.Fprintf(os.Stderr, format+"\n", values...)
	os.Exit(1)
}
