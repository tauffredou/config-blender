// Command configblender is the MVP CLI: `put` creates/updates a Recipe
// locally (GitOps only for v1 — docs/05-recipe-and-crd.md §5.3), `list`,
// `resolve` and `explain` consult Recipes either locally or via the
// central service (docs/02-resolution-model.md §2.3), `backup` and
// `restore --check` take and verify database backups
// (docs/05-recipe-and-crd.md, "Backup and restore").
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"gopkg.in/yaml.v3"

	"configblender/internal/cli"
	"configblender/internal/gitsourcedb"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}

	var err error
	switch os.Args[1] {
	case "put":
		err = runPut(os.Args[2:])
	case "rollback":
		err = runRollback(os.Args[2:])
	case "list":
		err = runList(os.Args[2:])
	case "get":
		err = runGet(os.Args[2:])
	case "history":
		err = runHistory(os.Args[2:])
	case "resolve":
		err = runResolve(os.Args[2:])
	case "explain":
		err = runExplain(os.Args[2:])
	case "source":
		err = runSource(os.Args[2:])
	case "backup":
		err = runBackup(os.Args[2:])
	case "restore":
		err = runRestore(os.Args[2:])
	case "-h", "--help", "help":
		usage()
		return
	default:
		usage()
		os.Exit(2)
	}

	if err != nil {
		fmt.Fprintln(os.Stderr, "configblender:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `usage:
  configblender put --db <path> --file <recipe.yaml>
  configblender rollback --db <path> --recipe <name> --version <n>
  configblender list <target>
  configblender get <target> --recipe <name> [--version <n>]
  configblender history <target> --recipe <name>
  configblender resolve <target> --recipe <name>
  configblender explain <target> --recipe <name> [--key <dot.path>] [--annotate]
  configblender source put <target> --name <name> --repo <url> [credential flags]
  configblender source list <target>
  configblender source delete <target> --name <name>
  configblender source test <target> --repo <url> [credential flags]
  configblender backup <target> -o <file> [--force]
  configblender restore --check <file>

<target> is --db <path> (a local Recipe database) or --central-url <url> [--central-ca <pem file>].

With --central-url, set CONFIGBLENDER_API_KEY to a service account's API key (cbk_...): it is sent as
"Authorization: Bearer <key>" on every call, and the central service requires it for every call, reads
included — any role may read; source put, source delete and source test need a source-manager or admin
account. --central-ca trusts a private CA (PEM), on top of the system roots, for an https:// URL.

put and rollback are local only: for v1, creating or changing a Recipe is GitOps, not a network call.
Every put is versioned (Vault-KV-v2-style); use history/get --version to inspect and rollback to revert.
history prints version, date and author: the account for a write through the central service,
local:<OS user> for a local put/rollback, "—" for a version written before authors were recorded.

A layer's source is a reference to a preconfigured Git source (see "source" above), not a raw repo
URL — register a source once, then point layers at it by name. A source's credentials, if the repo is
private, are stored in the Recipe DB itself (--username/--password/--password-stdin for HTTPS,
--ssh-key-file/--ssh-user/--ssh-key-passphrase for SSH — see "source put -h"); "source test" exercises
the same flags without saving anything, to verify a repo/credential pair first.

backup writes a consistent copy of the whole database to <file> (mode 0600; an existing file is refused
unless --force): with --central-url it needs an admin service account's key and works while the server
runs; with --db the server must be stopped. A backup holds the Git credentials in clear, every password
and API-key hash and the session-signing key: store it like the database itself. restore --check
verifies a backup and prints what it holds; restoring is offline: stop the server, replace its
--recipe-db file with the checked backup, start the server.`)
}

func runPut(args []string) error {
	fs := flag.NewFlagSet("put", flag.ExitOnError)
	dbPath := fs.String("db", "", "path to the Recipe database")
	specPath := fs.String("file", "", "path to a Recipe spec YAML file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dbPath == "" || *specPath == "" {
		return fmt.Errorf("--db and --file are required")
	}
	return cli.PutRecipe(*dbPath, *specPath)
}

func runRollback(args []string) error {
	fs := flag.NewFlagSet("rollback", flag.ExitOnError)
	dbPath := fs.String("db", "", "path to the Recipe database")
	recipeName := fs.String("recipe", "", "name of the Recipe to roll back")
	version := fs.Int("version", 0, "version to restore as the new latest version")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dbPath == "" || *recipeName == "" || *version <= 0 {
		return fmt.Errorf("--db, --recipe and a positive --version are required")
	}
	return cli.RollbackRecipe(*dbPath, *recipeName, *version)
}

func runList(args []string) error {
	fs := flag.NewFlagSet("list", flag.ExitOnError)
	target := addTargetFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}

	names, err := cli.ListRecipeNames(target.get())
	if err != nil {
		return err
	}
	for _, name := range names {
		fmt.Println(name)
	}
	return nil
}

func runGet(args []string) error {
	fs := flag.NewFlagSet("get", flag.ExitOnError)
	target := addTargetFlags(fs)
	recipeName := fs.String("recipe", "", "name of the Recipe to fetch")
	version := fs.Int("version", 0, "specific version to fetch (default: latest)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *recipeName == "" {
		return fmt.Errorf("--recipe is required")
	}

	spec, err := cli.GetRecipeSpec(target.get(), *recipeName, *version)
	if err != nil {
		return err
	}
	return printYAML(spec)
}

func runHistory(args []string) error {
	fs := flag.NewFlagSet("history", flag.ExitOnError)
	target := addTargetFlags(fs)
	recipeName := fs.String("recipe", "", "name of the Recipe")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *recipeName == "" {
		return fmt.Errorf("--recipe is required")
	}

	versions, err := cli.ListRecipeVersions(target.get(), *recipeName)
	if err != nil {
		return err
	}
	for _, v := range versions {
		fmt.Printf("%d\t%s\t%s\n", v.Version, v.UpdatedAt.Format("2006-01-02T15:04:05Z07:00"), cli.DisplayAuthor(v.Author))
	}
	return nil
}

func runResolve(args []string) error {
	fs := flag.NewFlagSet("resolve", flag.ExitOnError)
	target := addTargetFlags(fs)
	recipeName := fs.String("recipe", "", "name of the Recipe to resolve")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *recipeName == "" {
		return fmt.Errorf("--recipe is required")
	}

	res, err := cli.ResolveRecipe(target.get(), *recipeName)
	if err != nil {
		return err
	}
	return printYAML(res.Config)
}

func runExplain(args []string) error {
	fs := flag.NewFlagSet("explain", flag.ExitOnError)
	target := addTargetFlags(fs)
	recipeName := fs.String("recipe", "", "name of the Recipe to resolve")
	key := fs.String("key", "", "dot-separated key path to look up, e.g. server.middlewares (default: the whole tree)")
	annotate := fs.Bool("annotate", false, "print the final config with each value annotated by the layer (and Git source) that produced it, instead of the raw provenance tree")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *recipeName == "" {
		return fmt.Errorf("--recipe is required")
	}

	res, err := cli.ResolveRecipe(target.get(), *recipeName)
	if err != nil {
		return err
	}

	if *annotate {
		var cfg, exp any = res.Config, res.Explain
		if *key != "" {
			var ok bool
			cfg, ok = cli.LookupPath(res.Config, *key)
			if !ok {
				return fmt.Errorf("key %q not found in the resolved config", *key)
			}
			exp, _ = cli.LookupPath(res.Explain, *key)
		}
		fmt.Println(cli.FormatAnnotated(cfg, exp))
		return nil
	}

	if *key == "" {
		return printYAML(res.Explain)
	}

	source, ok := cli.LookupPath(res.Explain, *key)
	if !ok {
		return fmt.Errorf("key %q not found in the resolved config", *key)
	}
	return printYAML(source)
}

func runSource(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: configblender source (put|list|delete|test) ...")
	}
	switch args[0] {
	case "put":
		return runSourcePut(args[1:])
	case "list":
		return runSourceList(args[1:])
	case "delete":
		return runSourceDelete(args[1:])
	case "test":
		return runSourceTest(args[1:])
	default:
		return fmt.Errorf("unknown source subcommand %q (want put, list, delete, or test)", args[0])
	}
}

func runBackup(args []string) error {
	fs := flag.NewFlagSet("backup", flag.ExitOnError)
	target := addTargetFlags(fs)
	out := fs.String("o", "", "file to write the backup to (mode 0600)")
	force := fs.Bool("force", false, "overwrite the -o file if it already exists")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *out == "" {
		return fmt.Errorf("-o <file> is required")
	}

	n, err := cli.Backup(target.get(), *out, *force)
	if err != nil {
		return err
	}
	fmt.Printf("backup written to %s (%d bytes)\n", *out, n)
	return nil
}

func runRestore(args []string) error {
	fs := flag.NewFlagSet("restore", flag.ExitOnError)
	check := fs.String("check", "", "backup file to verify")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *check == "" {
		return fmt.Errorf("only restore --check <file> exists: restoring is offline — stop the server, replace its --recipe-db file with a checked backup, start the server")
	}

	sum, err := cli.CheckBackup(*check)
	if err != nil {
		return err
	}
	sessionKey := "absent (no central service has run on it: existing browser sessions will not carry over)"
	if sum.SessionKey {
		sessionKey = "present"
	}
	fmt.Printf("ok: %s is a complete configblender database (%d bytes)\n", *check, sum.Size)
	fmt.Printf("recipes:\t%d (%d versions)\n", sum.Recipes, sum.RecipeVersions)
	fmt.Printf("git sources:\t%d\n", sum.Sources)
	fmt.Printf("accounts:\t%d human, %d service\n", sum.HumanAccounts, sum.ServiceAccounts)
	fmt.Printf("session key:\t%s\n", sessionKey)
	return nil
}

// credentialFlags are the source-credential flags shared by `source put`
// (which stores them — docs/04-kubernetes.md §4.1: the Recipe DB is the
// only place Git credentials live now, no environment-variable fallback)
// and `source test` (which only exercises them, never stores them).
type credentialFlags struct {
	username         *string
	password         *string
	passwordStdin    *bool
	sshKeyFile       *string
	sshUser          *string
	sshKeyPassphrase *string
}

func addCredentialFlags(fs *flag.FlagSet) *credentialFlags {
	return &credentialFlags{
		username:         fs.String("username", "", "HTTP basic auth username, for a private repo (with --password or --password-stdin)"),
		password:         fs.String("password", "", "HTTP basic auth password or access token (with --username) — prefer --password-stdin to keep it out of shell history and process listings"),
		passwordStdin:    fs.Bool("password-stdin", false, "read the password/token from stdin instead of --password"),
		sshKeyFile:       fs.String("ssh-key-file", "", "path to a PEM-encoded SSH private key, for a private repo over SSH"),
		sshUser:          fs.String("ssh-user", "", `SSH username (default "git")`),
		sshKeyPassphrase: fs.String("ssh-key-passphrase", "", "passphrase for --ssh-key-file, if it's encrypted"),
	}
}

// credentials resolves the parsed flags into a Credentials value, or nil if
// none were set (unauthenticated). Must be called after fs.Parse.
func (f *credentialFlags) credentials() (*gitsourcedb.Credentials, error) {
	if *f.passwordStdin {
		data, err := io.ReadAll(os.Stdin)
		if err != nil {
			return nil, fmt.Errorf("reading password from stdin: %w", err)
		}
		*f.password = strings.TrimSpace(string(data))
	}

	switch {
	case *f.username != "" || *f.password != "":
		return &gitsourcedb.Credentials{Username: *f.username, Password: *f.password}, nil
	case *f.sshKeyFile != "":
		key, err := os.ReadFile(*f.sshKeyFile)
		if err != nil {
			return nil, fmt.Errorf("reading --ssh-key-file: %w", err)
		}
		return &gitsourcedb.Credentials{SSHKey: string(key), SSHUser: *f.sshUser, SSHKeyPassphrase: *f.sshKeyPassphrase}, nil
	}
	return nil, nil
}

func runSourcePut(args []string) error {
	fs := flag.NewFlagSet("source put", flag.ExitOnError)
	target := addTargetFlags(fs)
	name := fs.String("name", "", "name layers will reference this source by (LayerSpec.source.sourceRef)")
	repo := fs.String("repo", "", "repository URL")
	credFlags := addCredentialFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *name == "" || *repo == "" {
		return fmt.Errorf("--name and --repo are required")
	}

	auth, err := credFlags.credentials()
	if err != nil {
		return err
	}
	return cli.PutSource(target.get(), &gitsourcedb.GitSource{Name: *name, Repo: *repo, Auth: auth})
}

func runSourceTest(args []string) error {
	fs := flag.NewFlagSet("source test", flag.ExitOnError)
	target := addTargetFlags(fs)
	repo := fs.String("repo", "", "repository URL to test")
	credFlags := addCredentialFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *repo == "" {
		return fmt.Errorf("--repo is required")
	}

	auth, err := credFlags.credentials()
	if err != nil {
		return err
	}
	if err := cli.TestSourceConnection(target.get(), *repo, auth); err != nil {
		return err
	}
	fmt.Println("ok: connection succeeded")
	return nil
}

func runSourceList(args []string) error {
	fs := flag.NewFlagSet("source list", flag.ExitOnError)
	target := addTargetFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}

	sources, err := cli.ListSources(target.get())
	if err != nil {
		return err
	}
	for _, src := range sources {
		fmt.Printf("%s\t%s\n", src.Name, src.Repo)
	}
	return nil
}

func runSourceDelete(args []string) error {
	fs := flag.NewFlagSet("source delete", flag.ExitOnError)
	target := addTargetFlags(fs)
	name := fs.String("name", "", "name of the Git source to delete")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *name == "" {
		return fmt.Errorf("--name is required")
	}
	return cli.DeleteSource(target.get(), *name)
}

// targetFlags are --db/--central-url/--central-ca, shared by every
// subcommand that works either locally or against the central service.
type targetFlags struct {
	db, centralURL, centralCA *string
}

func addTargetFlags(fs *flag.FlagSet) *targetFlags {
	return &targetFlags{
		db:         fs.String("db", "", "path to a local Recipe database — mutually exclusive with --central-url"),
		centralURL: fs.String("central-url", "", "base URL of the central service — mutually exclusive with --db; authenticated with the API key in "+cli.APIKeyEnv),
		centralCA:  fs.String("central-ca", "", "PEM file of a private CA to trust, on top of the system roots, for an https:// --central-url"),
	}
}

// get returns the parsed flags as a cli.Target. Must be called after fs.Parse.
func (f *targetFlags) get() cli.Target {
	return cli.Target{DB: *f.db, CentralURL: *f.centralURL, CentralCA: *f.centralCA}
}

func printYAML(v any) error {
	out, err := yaml.Marshal(v)
	if err != nil {
		return err
	}
	_, err = os.Stdout.Write(out)
	return err
}
