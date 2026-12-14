package main

import "testing"

// monitors and environments list one project. Their help says the project
// defaults to the current directory's, and every other project command reads it
// from the flag, then .bugbarn.json, then the global config. They used to read
// the flag only, so without it the request carried no project at all.
func TestProjectCommandsResolveTheProjectLikeTheOthers(t *testing.T) {
	commands := map[string]func([]string) error{
		"monitors":     cmdMonitors,
		"environments": cmdEnvironments,
	}
	for name, cmd := range commands {
		t.Run(name, func(t *testing.T) {
			srv := newScripted(t, 200, `{}`)
			cfg := apiKeyConfig(srv.URL)
			cfg.Project = "from-config"
			useConfig(t, cfg)
			dir := inEmptyDir(t)

			project := func() string {
				t.Helper()
				srv.mu.Lock()
				defer srv.mu.Unlock()
				if len(srv.seen) == 0 {
					t.Fatal("no request reached the server")
				}
				return srv.seen[len(srv.seen)-1].Header.Get("X-BugBarn-Project")
			}

			if _, err := runCmd(t, cmd); err != nil {
				t.Fatal(err)
			}
			if got := project(); got != "from-config" {
				t.Errorf("no flag, no .bugbarn.json: project = %q, want the global config's from-config", got)
			}

			if err := writeFile(dir, localConfigFile, `{"project":"from-dir"}`); err != nil {
				t.Fatal(err)
			}
			if _, err := runCmd(t, cmd); err != nil {
				t.Fatal(err)
			}
			if got := project(); got != "from-dir" {
				t.Errorf(".bugbarn.json: project = %q, want from-dir", got)
			}

			if _, err := runCmd(t, cmd, "--project", "from-flag"); err != nil {
				t.Fatal(err)
			}
			if got := project(); got != "from-flag" {
				t.Errorf("--project: project = %q, want from-flag", got)
			}
		})
	}
}
