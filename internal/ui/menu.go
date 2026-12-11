package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/AlecAivazis/survey/v2"

	"bipolar/internal/profiles"
	"bipolar/internal/shell"
)

// RunMainMenu is the top-level interactive loop.
func RunMainMenu() error {
	for {
		_, rcFile, err := shell.DetectShell()
		if err != nil {
			rcFile = ""
		}

		aliasesOption := "Install Git Short Aliases"
		if rcFile != "" && shell.CheckAliasesInstalled(rcFile) {
			aliasesOption = "Uninstall Git Short Aliases"
		}

		var choice string
		prompt := &survey.Select{
			Message: "Bipolar  —  Git SSH Profile Manager",
			Options: []string{
				"Configure Profiles",
				aliasesOption,
				"Repair Bipolar",
				"Exit",
			},
		}

		if err := survey.AskOne(prompt, &choice); err != nil {
			printExitHint()
			return nil
		}

		switch choice {
		case "Configure Profiles":
			if err := runConfigureProfiles(); err != nil {
				fmt.Printf("Error: %v\n", err)
			}
		case "Install Git Short Aliases":
			runInstallAliases(rcFile)
		case "Uninstall Git Short Aliases":
			runUninstallAliases(rcFile)
		case "Repair Bipolar":
			runRepair()
		case "Exit":
			printExitHint()
			return nil
		}
	}
}

func printExitHint() {
	_, rcFile, err := shell.DetectShell()
	if err != nil {
		return
	}
	fmt.Printf("\nPlease run \033[1msource %s\033[0m for changes to take effect.\n\n", rcFile)
}

// ── Configure Profiles ──────────────────────────────────────────────────────

func runConfigureProfiles() error {
	confPath := shell.ProfilesConfPath()

	for {
		profs, err := profiles.Load(confPath)
		if err != nil {
			return fmt.Errorf("cannot load profiles: %w", err)
		}

		// Build the menu: one entry per profile, then add, then back.
		// Each entry shows its commit identity (if set) and a 🔏 signing marker.
		options := []string{}
		for _, p := range profs {
			label := fmt.Sprintf("[%s]", p.Name)
			if id := identityHint(p); id != "" {
				label += "  " + id
			}
			if p.Sign {
				label += "  🔏"
			}
			options = append(options, label)
		}
		options = append(options, "+ Add new profile", "Back")

		var choice string
		if err := survey.AskOne(&survey.Select{
			Message: "Configure Profiles",
			Options: options,
			Help:    "Select a profile to edit or delete it, or add a new one.",
		}, &choice); err != nil {
			return nil
		}

		switch {
		case choice == "Back":
			return nil

		case choice == "+ Add new profile":
			if err := addProfile(confPath, profs); err != nil && err != ErrCancelled {
				fmt.Printf("Error: %v\n", err)
			}

		default:
			// Extract the profile name between the brackets, ignoring any
			// trailing marker (e.g. the 🔏 signing indicator).
			name := choice
			if lb := strings.Index(choice, "["); lb >= 0 {
				if rb := strings.Index(choice[lb:], "]"); rb > 0 {
					name = choice[lb+1 : lb+rb]
				}
			}
			runProfileSubmenu(confPath, profs, name)
		}
	}
}

func runProfileSubmenu(confPath string, profs []profiles.Profile, name string) {
	title := fmt.Sprintf("Profile  [%s]", name)
	for _, p := range profs {
		if p.Name == name {
			if id := identityHint(p); id != "" {
				title += "  " + id
			}
			if p.Sign {
				title += "  🔏 signing enabled"
			}
			break
		}
	}

	var choice string
	if err := survey.AskOne(&survey.Select{
		Message: title,
		Options: []string{
			fmt.Sprintf("Edit [%s]", name),
			fmt.Sprintf("Delete [%s]", name),
			"Back",
		},
	}, &choice); err != nil {
		return
	}

	switch {
	case strings.HasPrefix(choice, "Edit"):
		if err := editProfile(confPath, profs, name); err != nil && err != ErrCancelled {
			fmt.Printf("Error: %v\n", err)
		}
	case strings.HasPrefix(choice, "Delete"):
		if err := deleteProfile(confPath, profs, name); err != nil {
			fmt.Printf("Error: %v\n", err)
		}
	}
}

// promptSigning asks whether to enable commit signing and, if so, which key to
// sign with. keyFile is the profile's SSH auth key, offered as the default
// signing key. defaultEnabled / defaultReuse seed the prompts when editing.
// Returns (enabled, signKey, err); err is ErrCancelled if the user aborts.
func promptSigning(keyFile string, defaultEnabled, defaultReuse bool) (bool, string, error) {
	var enable bool
	if err := survey.AskOne(&survey.Confirm{
		Message: "Enable commit signing for this profile?",
		Default: defaultEnabled,
		Help:    "Signs commits and tags with an SSH key (git's SSH signing, requires git 2.34+).",
	}, &enable); err != nil {
		return false, "", ErrCancelled
	}
	if !enable {
		return false, "", nil
	}

	var reuse bool
	if err := survey.AskOne(&survey.Confirm{
		Message: fmt.Sprintf("Sign with this profile's SSH key? (%s)", keyFile),
		Default: defaultReuse,
		Help:    "Choose No to pick a different key (e.g. a dedicated signing key).",
	}, &reuse); err != nil {
		return false, "", ErrCancelled
	}
	if reuse {
		return true, keyFile, nil
	}

	fmt.Println("\nSelect signing key file:")
	picked, err := PickFile(sshDir())
	if err != nil {
		return false, "", ErrCancelled
	}
	return true, toTildePath(picked), nil
}

// promptCert asks whether the profile authenticates with an SSH certificate
// (ssh -o CertificateFile=...) and, if so, which one. current is the existing
// value when editing. Returns ("", nil) when no certificate is used.
func promptCert(current string) (string, error) {
	var use bool
	if err := survey.AskOne(&survey.Confirm{
		Message: "Use an SSH certificate with this key? (optional)",
		Default: current != "",
		Help:    "For orgs that require SSH certificates, e.g. ~/.ssh/<user>-cert.pub. Passed to ssh as -o CertificateFile=...",
	}, &use); err != nil {
		return "", ErrCancelled
	}
	if !use {
		return "", nil
	}
	if current != "" {
		var keep bool
		if err := survey.AskOne(&survey.Confirm{
			Message: fmt.Sprintf("Keep current certificate? (%s)", current),
			Default: true,
		}, &keep); err != nil {
			return "", ErrCancelled
		}
		if keep {
			return current, nil
		}
	}
	fmt.Println("\nSelect SSH certificate file:")
	picked, err := PickFile(sshDir())
	if err != nil {
		return "", ErrCancelled
	}
	return toTildePath(picked), nil
}

func addProfile(confPath string, profs []profiles.Profile) error {
	fmt.Println()

	var name string
	if err := survey.AskOne(&survey.Input{
		Message: "Profile name:",
		Help:    "A short label, e.g. Work or PersonalGitHub",
	}, &name, survey.WithValidator(survey.Required)); err != nil {
		return ErrCancelled
	}
	name = strings.TrimSpace(name)

	for _, p := range profs {
		if strings.EqualFold(p.Name, name) {
			fmt.Printf("\033[33mProfile [%s] already exists — use Edit to modify it.\033[0m\n\n", name)
			return nil
		}
	}

	var orgPattern string
	if err := survey.AskOne(&survey.Input{
		Message: "Org / username pattern:",
		Help:    "Exact string or regex. Examples: myorg   ^(alice|bob)$   .*",
	}, &orgPattern, survey.WithValidator(survey.Required)); err != nil {
		return ErrCancelled
	}

	fmt.Println("\nSelect SSH private key file:")
	keyFile, err := PickFile(sshDir())
	if err != nil {
		return ErrCancelled
	}
	keyFile = toTildePath(keyFile)

	certFile, err := promptCert("")
	if err != nil {
		return err
	}

	var gitName string
	if err := survey.AskOne(&survey.Input{
		Message: "Git user.name (optional):",
		Help:    "Name used for commits under this profile. Leave blank to keep global config.",
	}, &gitName); err != nil {
		return ErrCancelled
	}

	var gitEmail string
	if err := survey.AskOne(&survey.Input{
		Message: "Git user.email (optional):",
		Help:    "Email used for commits under this profile. Leave blank to keep global config.",
	}, &gitEmail); err != nil {
		return ErrCancelled
	}

	var ghUser string
	if err := survey.AskOne(&survey.Input{
		Message: "GitHub username for HTTPS (optional):",
		Help:    "An account already logged in with gh auth login. Leave blank to use existing credentials.",
	}, &ghUser); err != nil {
		return ErrCancelled
	}

	sign, signKey, err := promptSigning(keyFile, false, true)
	if err != nil {
		return err
	}

	newProf := profiles.Profile{
		Name:       name,
		KeyFile:    keyFile,
		CertFile:   certFile,
		GitName:    strings.TrimSpace(gitName),
		GitEmail:   strings.TrimSpace(gitEmail),
		GHUser:     strings.TrimSpace(ghUser),
		Sign:       sign,
		SignKey:    signKey,
		OrgPattern: strings.TrimSpace(orgPattern),
	}

	profs = append(profs, newProf)

	if err := profiles.Save(confPath, profs); err != nil {
		return fmt.Errorf("cannot save profiles: %w", err)
	}

	fmt.Printf("\n\033[32m✓ Profile [%s] added.\033[0m\n\n", name)
	return nil
}

func editProfile(confPath string, profs []profiles.Profile, name string) error {
	idx := -1
	for i, p := range profs {
		if p.Name == name {
			idx = i
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("profile [%s] not found", name)
	}

	p := profs[idx]
	fmt.Println()

	var newName string
	if err := survey.AskOne(&survey.Input{
		Message: "Profile name:",
		Default: p.Name,
	}, &newName, survey.WithValidator(survey.Required)); err != nil {
		return ErrCancelled
	}

	var orgPattern string
	if err := survey.AskOne(&survey.Input{
		Message: "Org / username pattern:",
		Default: p.OrgPattern,
		Help:    "Exact string or regex. Examples: myorg   ^(alice|bob)$   .*",
	}, &orgPattern, survey.WithValidator(survey.Required)); err != nil {
		return ErrCancelled
	}

	var changeKey bool
	if err := survey.AskOne(&survey.Confirm{
		Message: fmt.Sprintf("Change key file? (current: %s)", p.KeyFile),
		Default: false,
	}, &changeKey); err != nil {
		return ErrCancelled
	}

	keyFile := p.KeyFile
	if changeKey {
		fmt.Println("\nSelect SSH private key file:")
		picked, err := PickFile(sshDir())
		if err != nil {
			return ErrCancelled
		}
		keyFile = toTildePath(picked)
	}

	certFile, err := promptCert(p.CertFile)
	if err != nil {
		return err
	}

	var gitName string
	if err := survey.AskOne(&survey.Input{
		Message: "Git user.name (optional):",
		Default: p.GitName,
		Help:    "Name used for commits under this profile. Leave blank to keep global config.",
	}, &gitName); err != nil {
		return ErrCancelled
	}

	var gitEmail string
	if err := survey.AskOne(&survey.Input{
		Message: "Git user.email (optional):",
		Default: p.GitEmail,
		Help:    "Email used for commits under this profile. Leave blank to keep global config.",
	}, &gitEmail); err != nil {
		return ErrCancelled
	}

	var ghUser string
	if err := survey.AskOne(&survey.Input{
		Default: p.GHUser,
		Message: "GitHub username for HTTPS (optional):",
		Help:    "An account already logged in with gh auth login. Leave blank to use existing credentials.",
	}, &ghUser); err != nil {
		return ErrCancelled
	}

	defaultReuse := p.SignKey == "" || p.SignKey == p.KeyFile
	sign, signKey, err := promptSigning(keyFile, p.Sign, defaultReuse)
	if err != nil {
		return err
	}

	profs[idx] = profiles.Profile{
		Name:       strings.TrimSpace(newName),
		KeyFile:    keyFile,
		CertFile:   certFile,
		GitName:    strings.TrimSpace(gitName),
		GitEmail:   strings.TrimSpace(gitEmail),
		GHUser:     strings.TrimSpace(ghUser),
		Sign:       sign,
		SignKey:    signKey,
		OrgPattern: strings.TrimSpace(orgPattern),
	}

	if err := profiles.Save(confPath, profs); err != nil {
		return fmt.Errorf("cannot save profiles: %w", err)
	}

	fmt.Printf("\n\033[32m✓ Profile [%s] updated.\033[0m\n\n", newName)
	return nil
}

func deleteProfile(confPath string, profs []profiles.Profile, name string) error {
	var confirm bool
	if err := survey.AskOne(&survey.Confirm{
		Message: fmt.Sprintf("Delete profile [%s]? This cannot be undone.", name),
		Default: false,
	}, &confirm); err != nil || !confirm {
		return nil
	}

	var kept []profiles.Profile
	for _, p := range profs {
		if p.Name != name {
			kept = append(kept, p)
		}
	}

	if err := profiles.Save(confPath, kept); err != nil {
		return fmt.Errorf("cannot save profiles: %w", err)
	}

	fmt.Printf("\033[32m✓ Profile [%s] deleted.\033[0m\n\n", name)
	return nil
}

// ── Repair Bipolar ───────────────────────────────────────────────────────────

func runRepair() {
	fmt.Printf("\n\033[1mRunning Bipolar diagnostics...\033[0m\n\n")

	shellName, rcFile, err := shell.DetectShell()
	if err != nil {
		fmt.Printf("  \033[31m✗ Shell detection failed: %v\033[0m\n\n", err)
		return
	}
	fmt.Printf("  Shell: \033[1m%s\033[0m  |  RC file: \033[1m%s\033[0m\n\n", shellName, rcFile)

	// Check the rc function block.
	rcExists, rcUpToDate, err := shell.CheckRCFile(rcFile)
	if err != nil {
		fmt.Printf("  \033[31m✗ RC file check error: %v\033[0m\n", err)
	} else if !rcExists {
		fmt.Printf("  \033[31m✗ git-dispatch function not found in %s\033[0m\n", rcFile)
		var fix bool
		_ = survey.AskOne(&survey.Confirm{Message: "Install it now?", Default: true}, &fix)
		if fix {
			if err := shell.InstallToRCFile(rcFile); err != nil {
				fmt.Printf("    \033[31mError: %v\033[0m\n", err)
			} else {
				fmt.Printf("    \033[32m✓ Installed.  Run: source %s\033[0m\n", rcFile)
			}
		}
	} else if !rcUpToDate {
		fmt.Printf("  \033[33m⚠ git-dispatch function in %s is outdated\033[0m\n", rcFile)
		var fix bool
		_ = survey.AskOne(&survey.Confirm{Message: "Update it to the latest version?", Default: true}, &fix)
		if fix {
			if err := shell.UpdateInRCFile(rcFile); err != nil {
				fmt.Printf("    \033[31mError: %v\033[0m\n", err)
			} else {
				fmt.Printf("    \033[32m✓ Updated.  Run: source %s\033[0m\n", rcFile)
			}
		}
	} else {
		fmt.Printf("  \033[32m✓ git-dispatch function is present and up to date\033[0m\n")
	}

	// Check profiles config.
	confPath := shell.ProfilesConfPath()
	if !shell.CheckProfilesConf() {
		fmt.Printf("  \033[31m✗ Profiles config not found at %s\033[0m\n", confPath)
		var fix bool
		_ = survey.AskOne(&survey.Confirm{Message: "Create a default config?", Default: true}, &fix)
		if fix {
			if err := shell.CreateDefaultProfilesConf(); err != nil {
				fmt.Printf("    \033[31mError: %v\033[0m\n", err)
			} else {
				fmt.Printf("    \033[32m✓ Created default profiles config\033[0m\n")
			}
		}
	} else {
		valid, issues := profiles.ValidateSyntax(confPath)
		if !valid {
			fmt.Printf("  \033[33m⚠ Profiles config has issues:\033[0m\n")
			for _, issue := range issues {
				fmt.Printf("      - %s\n", issue)
			}
		} else {
			profs, _ := profiles.Load(confPath)
			fmt.Printf("  \033[32m✓ Profiles config is valid  (%d profile(s))\033[0m\n", len(profs))
		}
	}

	fmt.Println()
}

// ── Git Short Aliases ────────────────────────────────────────────────────────

func runInstallAliases(rcFile string) {
	if rcFile == "" {
		fmt.Println("\033[31m✗ Could not detect shell rc file.\033[0m")
		return
	}

	fmt.Printf("\nThe following aliases will be added to \033[1m%s\033[0m:\n\n", rcFile)
	fmt.Println("  ga   →  git add")
	fmt.Println("  gaa  →  git add --all")
	fmt.Println("  gc   →  git commit")
	fmt.Println("  gcm  →  git commit -m")
	fmt.Println("  gp   →  git push")
	fmt.Println("  gpl  →  git pull")
	fmt.Println("  gst  →  git status")
	fmt.Println("  gco  →  git checkout")
	fmt.Println("  gb   →  git branch")
	fmt.Println("  gd   →  git diff")
	fmt.Println("  gl   →  git log --oneline")
	fmt.Println()

	var confirm bool
	if err := survey.AskOne(&survey.Confirm{
		Message: "Install git short aliases?",
		Default: true,
	}, &confirm); err != nil || !confirm {
		return
	}

	if err := shell.InstallAliases(rcFile); err != nil {
		fmt.Printf("\033[31m✗ Error: %v\033[0m\n\n", err)
		return
	}
	fmt.Printf("\n\033[32m✓ Git aliases installed.\033[0m  Run: \033[1msource %s\033[0m\n\n", rcFile)
}

func runUninstallAliases(rcFile string) {
	if rcFile == "" {
		fmt.Println("\033[31m✗ Could not detect shell rc file.\033[0m")
		return
	}

	var confirm bool
	if err := survey.AskOne(&survey.Confirm{
		Message: "Remove git short aliases?",
		Default: false,
	}, &confirm); err != nil || !confirm {
		return
	}

	if err := shell.UninstallAliases(rcFile); err != nil {
		fmt.Printf("\033[31m✗ Error: %v\033[0m\n\n", err)
		return
	}
	fmt.Printf("\n\033[32m✓ Git aliases removed.\033[0m  Run: \033[1msource %s\033[0m\n\n", rcFile)
}

// ── Helpers ──────────────────────────────────────────────────────────────────

func sshDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".ssh")
}

// identityHint returns a compact one-line commit identity for menu display,
// or "" if the profile keeps the global git config.
func identityHint(p profiles.Profile) string {
	switch {
	case p.GitName != "" && p.GitEmail != "":
		return fmt.Sprintf("%s <%s>", p.GitName, p.GitEmail)
	case p.GitEmail != "":
		return p.GitEmail
	case p.GitName != "":
		return p.GitName
	}
	return ""
}

// toTildePath replaces the home directory prefix with "~".
func toTildePath(path string) string {
	home, _ := os.UserHomeDir()
	if strings.HasPrefix(path, home+string(filepath.Separator)) {
		return "~" + path[len(home):]
	}
	return path
}
