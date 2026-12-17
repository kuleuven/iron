//nolint:goconst
package cli

import (
	"bufio"
	"cmp"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kuleuven/iron"
	"github.com/kuleuven/iron/api"
	"github.com/kuleuven/iron/cmd/iron/tabwriter"
	"github.com/kuleuven/iron/msg"
	"github.com/kuleuven/iron/transfer"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

const versionCommandName = "version"

const dryrunOption = "dry-run"

func (a *App) version() *cobra.Command {
	return &cobra.Command{
		Use:   versionCommandName,
		Short: "Print the version number of iron",
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Fprintln(cmd.OutOrStdout(), a.Version())
		},
	}
}

func (a *App) whoami() *cobra.Command {
	return &cobra.Command{
		Use:   "whoami",
		Short: "Print information about the current user and session",
		Long:  "Print information about the current user, including the zone, user type, connection details, working directories and group memberships.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			user, err := a.GetUser(cmd.Context(), a.Username)
			if err != nil {
				return err
			}

			groups, err := a.userGroups(cmd.Context())
			if err != nil {
				return err
			}

			localWorkdir, err := os.Getwd()
			if err != nil {
				return err
			}

			out := &tabwriter.TabWriter{
				Writer: cmd.OutOrStdout(),
			}

			defer out.Flush()

			for _, row := range a.whoamiRows(user, groups, localWorkdir) {
				fmt.Fprintf(out, "%s%s%s\t%s\n", Bold, row[0], Reset, row[1])
			}

			return nil
		},
	}
}

// whoamiRows builds the ordered key/value rows printed by the whoami command,
// omitting connection details that are not available.
func (a *App) whoamiRows(user *api.User, groups []string, localWorkdir string) [][2]string {
	env := a.Client.Env()

	rows := [][2]string{
		{"Environment", a.Environment},
		{"User", user.Name},
		{"Zone", user.Zone},
		{"ID", strconv.FormatInt(user.ID, 10)},
		{"Type", user.Type},
	}

	if env.ProxyUsername != "" && (env.ProxyUsername != user.Name || env.ProxyZone != user.Zone) {
		rows = append(rows, [2]string{"Proxy user", env.ProxyUsername + "#" + env.ProxyZone})
	}

	if host := hostPort(env.Host, env.Port); host != "" {
		rows = append(rows, [2]string{"Host", host})
	}

	if env.AuthScheme != "" {
		rows = append(rows, [2]string{"Authentication", env.AuthScheme})
	}

	if env.DefaultResource != "" {
		rows = append(rows, [2]string{"Default resource", env.DefaultResource})
	}

	if a.Workdir != "" {
		rows = append(rows, [2]string{"Remote workdir", a.Workdir})
	}

	if localWorkdir != "" {
		rows = append(rows, [2]string{"Local workdir", localWorkdir})
	}

	if !user.CreatedAt.IsZero() {
		rows = append(rows, [2]string{"Created", user.CreatedAt.Format(time.RFC3339)})
	}

	if len(groups) > 0 {
		rows = append(rows, [2]string{"Groups", strings.Join(groups, ", ")})
	}

	return rows
}

func hostPort(host string, port int) string {
	if host == "" || port == 0 {
		return host
	}

	return fmt.Sprintf("%s:%d", host, port)
}

// userGroups returns the groups the authenticated user is a member of,
// sorted alphabetically. The implicit personal group that shares the user's
// name is omitted.
func (a *App) userGroups(ctx context.Context) ([]string, error) {
	results := a.Query(msg.ICAT_COLUMN_COLL_USER_GROUP_NAME).With(
		api.Equal(msg.ICAT_COLUMN_USER_NAME, a.Username),
		api.Equal(msg.ICAT_COLUMN_USER_ZONE, a.Zone),
	).Execute(ctx)

	defer results.Close()

	var groups []string

	for results.Next() {
		var group string

		if err := results.Scan(&group); err != nil {
			return nil, err
		}

		if group == a.Username {
			continue
		}

		groups = append(groups, group)
	}

	if err := results.Err(); err != nil {
		return nil, err
	}

	slices.Sort(groups)

	return groups, nil
}

func NArgs(allowed ...int) func(cmd *cobra.Command, args []string) error {
	return func(cmd *cobra.Command, args []string) error {
		if slices.Contains(allowed, len(args)) {
			return nil
		}

		return fmt.Errorf("accepts %v arg(s), received %d", allowed, len(args))
	}
}

func (a *App) auth() *cobra.Command {
	use := "auth [flags] [environment]"
	args := cobra.MaximumNArgs(1)
	preRun := a.PreRunAuth
	longDescription := "Authenticate against the irods server that is currently configured in the environment."

	if a.configurator != nil {
		use += "\n  " + a.name + " auth [flags] <" + strings.Join(a.configurationArguments, "> <") + ">"
		args = NArgs(0, 1, len(a.configurationArguments))

		preRun = func(cmd *cobra.Command, args []string) error {
			// Update the current environment if the environment argument is given.
			if len(args) == 1 {
				a.Environment = args[0]
			}

			// If not enough arguments are provided for the configurator, fall back to the default PreRunAuth.
			if len(args) < 2 {
				return a.PreRunAuth(cmd, args)
			}

			return a.PreRunAuthConfigurator(cmd, args)
		}

		longDescription += "\n\nThe command 'auth [flags] <" + strings.Join(a.configurationArguments, "> <") + ">' will set up or reconfigure the irods environment. When combined with the '--workdir' flag, it allows specifying the working directory for the environment being configured."
	}

	cmd := &cobra.Command{
		Use:               use,
		Aliases:           []string{"authenticate", "iinit"},
		Short:             "Authenticate against the irods server.",
		Long:              longDescription,
		Args:              args,
		SilenceUsage:      true,
		PersistentPreRunE: preRun,
		RunE: func(cmd *cobra.Command, args []string) error {
			// Authenticate against the iRODS server and immediately close the connection.
			// The iron client will persist the retrieved authentication details.
			conn, err := a.Connect(cmd.Context())
			if err != nil {
				return err
			}

			return conn.Close()
		},
		PostRunE: func(cmd *cobra.Command, args []string) error {
			// Pass ForceReauthentication in the context to indicate that the workdir should be reset for all future clients
			ctx := context.WithValue(cmd.Context(), ForceReauthentication, true)

			if a.Workdir == "/" || a.Workdir == "/"+a.Client.Env().Zone || strings.HasPrefix(a.Workdir, "/"+a.Client.Env().Zone+"/") {
				// Save workdir again, as the saved record might have been reset by the config store,
				// or contain outdated connection details
				return a.saveWorkdir(ctx)
			}

			// Reset the workdir in the CLI if authenticated in a different zone
			return a.setDefaultWorkdir(ctx)
		},
	}

	cmd.Flags().BoolVar(&a.NonInteractive, "non-interactive", false, "Authenticate non-interactively, don't prompt any user input. Useful to fail gracefully in unattended scripts if the authentication method would unexpectedly request e.g. a password.")

	return cmd
}

func (a *App) mkdir() *cobra.Command {
	var recursive bool

	cmd := &cobra.Command{
		Use:               "mkdir <target path>",
		Short:             "Create a collection",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.CompleteArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if recursive {
				return a.CreateCollectionAll(cmd.Context(), a.Path(args[0]))
			}

			return a.CreateCollection(cmd.Context(), a.Path(args[0]))
		},
	}

	cmd.Flags().BoolVarP(&recursive, "parents", "p", false, "Create parents if necessary")

	return cmd
}

func (a *App) rmdir() *cobra.Command {
	var skip bool

	cmd := &cobra.Command{
		Use:               "rmdir <collection path>",
		Short:             "Remove a empty collection",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.CompleteArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.DeleteCollection(cmd.Context(), a.Path(args[0]), skip)
		},
	}

	cmd.Flags().BoolVarP(&skip, "skip-trash", "S", false, "Do not move to trash")

	return cmd
}

func (a *App) stat() *cobra.Command {
	var jsonFormat, listReplica bool

	cmd := &cobra.Command{
		Use:               "stat <path>",
		Aliases:           []string{"info"},
		Short:             "Get information about an object or collection",
		Long:              "Get information about an object or collection.",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.CompleteArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			path := a.Path(args[0])

			record, err := a.GetRecord(cmd.Context(), path, api.FetchMetadata, api.FetchAccess)
			if err != nil {
				return err
			}

			var printer Printer = &TablePrinter{
				Writer: &tabwriter.TabWriter{
					Writer: cmd.OutOrStdout(),
				},
				Zone: a.Zone,
			}

			if jsonFormat {
				printer = &JSONPrinter{
					Writer: cmd.OutOrStdout(),
				}
			}

			printer.Setup(true, true, listReplica)

			defer printer.Flush()

			printer.Print(path, record)

			return nil
		},
	}

	cmd.Flags().BoolVarP(&jsonFormat, "json", "j", false, "Output in JSON format")
	cmd.Flags().BoolVar(&listReplica, "replica", false, replicaDescription)

	return cmd
}

func (a *App) rm() *cobra.Command {
	var recursive, skip, perDirectory bool

	cmd := &cobra.Command{
		Use:               "rm <path>",
		Aliases:           []string{"delete", "del"},
		Short:             "Remove a data object or collection",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.CompleteArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			path := a.Path(args[0])

			obj, err := a.GetRecord(cmd.Context(), path)
			if err != nil {
				return err
			}

			if obj.IsDir() {
				if !recursive {
					return a.DeleteCollection(cmd.Context(), path, skip)
				}

				opts := transfer.Options{
					MaxQueued:  10000,
					MaxThreads: 1,
					Output:     cmd.OutOrStdout(),
				}
				flags := transfer.Flags{
					SkipTrash:          skip,
					RemovePerDirectory: perDirectory,
				}

				return a.RunWorker(opts, func(worker *transfer.Worker) {
					worker.RemoveDir(cmd.Context(), path, flags)
				})
			}

			return a.DeleteDataObject(cmd.Context(), path, skip)
		},
	}

	cmd.Flags().BoolVarP(&recursive, "recursive", "r", false, "Remove files in collection recursively")
	cmd.Flags().BoolVarP(&skip, "skip-trash", "S", false, "Do not move to trash")
	cmd.Flags().BoolVar(&perDirectory, "per-directory", false, "Remove each collection and its contents with a single recursive server-side operation instead of removing every data object individually")

	return cmd
}

func (a *App) replicate() *cobra.Command {
	var (
		trimReplicas  bool
		serverThreads int
	)

	cmd := &cobra.Command{
		Use:               "replicate <object path> <resource>...",
		Short:             "Replicate an object to one or more resources",
		Args:              cobra.MinimumNArgs(2),
		ValidArgsFunction: a.CompleteArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.replicateDataObject(cmd.Context(), a.Path(args[0]), args[1:], trimReplicas, serverThreads)
		},
	}

	cmd.Flags().BoolVar(&trimReplicas, "trim-replicas", false, "Trim replicas that are not on any of the target resources after replication")
	cmd.Flags().IntVar(&serverThreads, "server-threads", 1, "Number of server threads used for the replication")

	return cmd
}

func (a *App) replicateDataObject(ctx context.Context, path string, targetResourceNames []string, trimReplicas bool, serverThreads int) error {
	object, err := a.GetDataObject(ctx, path)
	if err != nil {
		return fmt.Errorf("cannot lookup data object: %w", err)
	}

	targets := make([]string, 0, len(targetResourceNames))

	for _, name := range targetResourceNames {
		targetResource, err := a.GetResource(ctx, name)
		if err != nil {
			return fmt.Errorf("cannot lookup target resource %s: %w", name, err)
		}

		if !slices.Contains(targets, targetResource.Name) {
			targets = append(targets, targetResource.Name)
		}
	}

	existingReplicas, otherReplicas := classifyReplicas(object, targets)

	changed, err := a.replicateToTargets(ctx, object.Path, targets, existingReplicas, serverThreads)
	if err != nil {
		return err
	}

	if !trimReplicas {
		return nil
	}

	// Replication may have created or repaired replicas, so look at the current state
	if changed {
		object, err = a.GetDataObject(ctx, object.Path)
		if err != nil {
			return fmt.Errorf("cannot lookup data object: %w", err)
		}

		_, otherReplicas = classifyReplicas(object, targets)
	}

	for _, replicaNumber := range otherReplicas {
		if err := a.TrimDataObjectReplica(ctx, object.Path, replicaNumber); err != nil {
			return fmt.Errorf("cannot trim data object replica: %w", err)
		}
	}

	return nil
}

// replicateToTargets replicates the object to each target that has no good
// replica yet, and reports whether any replication was performed.
func (a *App) replicateToTargets(ctx context.Context, path string, targets []string, existingReplicas map[string][]int, serverThreads int) (bool, error) {
	var changed bool

	for _, target := range targets {
		if len(existingReplicas[target]) > 0 {
			continue
		}

		if err := a.Client.WithNumThreads(serverThreads).ReplicateDataObject(ctx, path, target); err != nil {
			if api.Is(err, msg.REPLICA_IS_BEING_STAGED) {
				return changed, fmt.Errorf("archive is in GLACIER and is currently being restored, please resubmit request later")
			}

			return changed, fmt.Errorf("cannot replicate to %s: %w", target, err)
		}

		changed = true
	}

	return changed, nil
}

// classifyReplicas determines, for each target resource, whether a good replica
// exists on it, and the replica numbers that can be trimmed: replicas that are
// not on any target, and bad replicas.
func classifyReplicas(object *api.DataObject, targetResourceNames []string) (map[string][]int, []int) {
	// goodReplicas contains the replica numbers of good replicas for each target resource.
	goodReplicas := map[string][]int{}

	// otherReplicas contains the replica numbers of replicas that are not on any target or are bad replicas.
	var otherReplicas []int

	for _, replica := range object.Replicas {
		if replica.Status != "1" {
			// Bad replica, add to otherReplicas
			otherReplicas = append(otherReplicas, replica.Number)

			continue
		}

		idx := slices.IndexFunc(targetResourceNames, func(target string) bool {
			return replica.ResourceHierarchy == target || strings.HasPrefix(replica.ResourceHierarchy, target+";")
		})

		if idx < 0 {
			// Unknown target, add to otherReplicas
			otherReplicas = append(otherReplicas, replica.Number)

			continue
		}

		target := targetResourceNames[idx]

		goodReplicas[target] = append(goodReplicas[target], replica.Number)
	}

	return goodReplicas, otherReplicas
}

const (
	dataSizeKW                = "dataSize"
	replStatusKW              = "replStatus"
	staleReplicaStatus        = "0"
	goodReplicaStatus         = "1"
	intermediateReplicaStatus = "2"
	readLockedReplicaStatus   = "3"
	writeLockedReplicaStatus  = "4"
)

func (a *App) unlock() *cobra.Command {
	cmd := &cobra.Command{
		Use:               "unlock <path>",
		Short:             "Unlock a locked data object (with hierarchy errors) or all locked data objects in a collection",
		Long:              "Unlock a locked data object (with hierarchy errors) or all locked data objects in a collection and its subcollections",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.CompleteArgs,
		Hidden:            !a.Admin,
		RunE: func(cmd *cobra.Command, args []string) error {
			path := a.Path(args[0])

			obj, err := a.GetRecord(cmd.Context(), path)
			if err != nil {
				return err
			}

			if !obj.IsDir() {
				dataObj, ok := obj.Sys().(*api.DataObject)
				if !ok {
					return nil
				}

				return a.unlockObj(cmd, dataObj)
			}

			objs, err := a.findLockedObjs(cmd, path)
			if err != nil {
				return err
			}

			for _, obj := range objs {
				if err := a.unlockObj(cmd, &obj); err != nil {
					return err
				}
			}

			return nil
		},
	}

	return cmd
}

func (a *App) findLockedObjs(cmd *cobra.Command, path string) ([]api.DataObject, error) {
	var result []api.DataObject

	for _, filter := range []api.Condition{
		api.Equal(msg.ICAT_COLUMN_COLL_NAME, path),
		api.Like(msg.ICAT_COLUMN_COLL_NAME, api.EscapeLike(path)+"/%"),
	} {
		objs, err := a.ListDataObjects(cmd.Context(),
			filter,
			api.NotEqual(msg.ICAT_COLUMN_D_REPL_STATUS, staleReplicaStatus),
			api.NotEqual(msg.ICAT_COLUMN_D_REPL_STATUS, goodReplicaStatus),
		)
		if err != nil {
			return nil, err
		}

		result = append(result, objs...)
	}

	return result, nil
}

func (a *App) unlockObj(cmd *cobra.Command, dataObj *api.DataObject) error {
	for _, replica := range dataObj.Replicas {
		var status string

		switch replica.Status {
		case staleReplicaStatus, goodReplicaStatus:
			continue
		case intermediateReplicaStatus:
			status = staleReplicaStatus
		case readLockedReplicaStatus, writeLockedReplicaStatus:
			status = goodReplicaStatus
		default:
			return fmt.Errorf("cannot unlock replica %d of %s: unknown replica status %q", replica.Number, dataObj.Path, replica.Status)
		}

		fmt.Fprintf(cmd.OutOrStdout(), "Unlocking replica %d of %s\n", replica.Number, dataObj.Path)

		if replica.Status == intermediateReplicaStatus {
			if err := a.ModifyReplicaAttribute(cmd.Context(), dataObj.Path, replica, dataSizeKW, "0"); err != nil {
				return err
			}
		}

		if err := a.ModifyReplicaAttribute(cmd.Context(), dataObj.Path, replica, replStatusKW, status); err != nil {
			return err
		}
	}

	return nil
}

func (a *App) mv() *cobra.Command {
	examples := []string{
		"  " + a.name + " mv /path/to/collection1/file.txt /path/to/collection2/file.txt",
		"  " + a.name + " mv /path/to/collection1/file.txt /path/to/collection2/",
		"  " + a.name + " mv /path/to/collection1 /path/to/collection2/          (move collection1 to /path/to/collection2/collection1)",
		"  " + a.name + " mv /path/to/collection1/ /path/to/collection2/         (move contents of collection1 into collection2)",
	}

	var preserveMtime bool

	cmd := &cobra.Command{
		Use:               "mv <path> <target path>",
		Short:             "Move a data object or a collection, or move all contents of a collection to the target collection",
		Example:           strings.Join(examples, "\n"),
		Args:              cobra.ExactArgs(2),
		ValidArgsFunction: a.CompleteArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.HasSuffix(args[0], "/") {
				if !strings.HasSuffix(args[1], "/") {
					return ErrAmbiguousTarget
				}

				// Move all contents of the source collection into the target collection
				return a.moveDir(cmd.Context(), a.Path(args[0]), a.Path(args[1]))
			}

			src := a.Path(args[0])
			dest := args[1]

			if strings.HasSuffix(dest, "/") {
				dest = joinIrodsPath(dest, Name(src))
			}

			dest = a.Path(dest)

			obj, err := a.GetRecord(cmd.Context(), src)
			if err != nil {
				return err
			}

			if obj.IsDir() {
				err = a.RenameCollection(cmd.Context(), src, dest)
			} else {
				err = a.RenameDataObject(cmd.Context(), src, dest)
			}

			if err != nil || !preserveMtime {
				return err
			}

			return a.ModifyModificationTime(cmd.Context(), dest, obj.ModTime())
		},
	}

	cmd.Flags().BoolVar(&preserveMtime, "preserve-mtime", false, "Preserve modification time of files when moving. By default, the modification time is updated to the current time.")

	return cmd
}

func (a *App) moveDir(ctx context.Context, src, dest string) error {
	return a.Walk(ctx, src, func(path string, record api.Record, err error) error {
		if err != nil {
			return err
		}

		if path == src {
			return api.SkipSubDirs
		}

		target := joinIrodsPath(dest, Name(path))

		if record.IsDir() {
			if err := a.RenameCollection(ctx, path, target); err != nil {
				return err
			}

			return api.SkipDir
		}

		return a.RenameDataObject(ctx, path, target)
	})
}

const copyDescription = `Copy a file or directory to the target path.

When copying a collection, this command will compare the source and target, 
and only copy the missing parts. It can be repeated to keep the target up to date.
In this case, the target collection must end in a slash to avoid ambiguity.
If the source collection ends in a slash, files underneath will be placed directly
in the target collection. Otherwise, a subcollection with the same name will be created.

Use --target-environment to copy to a different iRODS environment.

--newer, --delete, --checksum, --include and --ignore apply only to collection copies.

Use --replica to read a specific source replica when copying one data object.`

func (a *App) cp() *cobra.Command {
	var (
		options           transfer.Options
		flags             transfer.Flags
		targetEnvironment string
		replicaNumber     int
	)

	examples := []string{
		"  " + a.name + " cp /path/to/collection1/file.txt /path/to/collection2/file.txt  (overwrite the target file if it exists)",
		"  " + a.name + " cp --exclusive /path/to/collection1/file.txt /path/to/collection2/ (fail if the target file exists)",
		"  " + a.name + " cp /path/to/collection1 /path/to/collection2/                   (copy source collection to target collection as a subcollection, target collection may exist)",
		"  " + a.name + " cp /path/to/collection1/ /path/to/collection2/                  (copy contents of source collection to target collection, target collection may exist)",
	}

	cmd := &cobra.Command{
		Use:               "cp <path> <target path>",
		Short:             "Copy a data object or a collection",
		Long:              copyDescription,
		Args:              cobra.ExactArgs(2),
		Example:           strings.Join(examples, "\n"),
		ValidArgsFunction: a.CompleteArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			flags.ReplicaNumber = nil

			selectedReplica, hasReplica, err := selectedReplicaNumber(cmd, replicaNumber)
			if err != nil {
				return err
			}

			if hasReplica {
				flags.ReplicaNumber = &selectedReplica
			}

			return a.runCopy(cmd, args, options, flags, targetEnvironment)
		},
	}

	addTransferFlags(cmd, &flags)
	addTransferOptionFlags(cmd, &options)
	cmd.Flags().BoolVarP(&flags.SkipTrash, "delete-skip-trash", "S", false, "Do not move to trash if a file is deleted")
	cmd.Flags().BoolVarP(&flags.CopyMetadata, "metadata", "m", false, "Copy AVU metadata along with the data objects and collections")
	cmd.Flags().BoolVar(&flags.CopyACL, "acl", false, "Copy access permissions along with the data objects and collections. May revoke your own access to the copies; use --admin to avoid this")
	cmd.Flags().BoolVar(&flags.MapACLZone, "acl-map-zone", false, "With --remote --acl, grant permissions of source-zone users and groups to the same names in the target zone")
	cmd.Flags().BoolVar(&flags.DisableUpdateInPlace, "no-update-in-place", false, "Replace existing objects instead of updating in place")
	cmd.Flags().StringVar(&targetEnvironment, "target-environment", "", "Environment label of the target iRODS server")
	addReplicaFlag(cmd, &replicaNumber)

	return cmd
}

// runCopy performs the cp command, copying a data object or a collection.
func (a *App) runCopy(cmd *cobra.Command, args []string, options transfer.Options, flags transfer.Flags, targetEnvironment string) error {
	paths, err := a.copyPaths(cmd.Context(), args, a.Workdir)
	if err != nil {
		return err
	}

	if flags.ReplicaNumber != nil && paths.directory {
		return errors.New("--replica can only be used when copying a single data object")
	}

	options.MaxQueued = 10000
	options.Output = cmd.OutOrStdout()

	if targetEnvironment != "" {
		return a.doRemoteTransfer(cmd, targetEnvironment, options, func(worker *transfer.Worker, workdir string) {
			paths.target = a.PathIn(args[1], workdir)
			if strings.HasSuffix(args[1], "/") && !strings.HasSuffix(args[0], "/") {
				paths.target = a.PathIn(joinIrodsPath(args[1], Name(paths.source)), workdir)
			}

			paths.copy(cmd.Context(), worker, true, flags)
		})
	}

	return a.RunWorker(options, func(worker *transfer.Worker) {
		paths.copy(cmd.Context(), worker, false, flags)
	})
}

func (a *App) doRemoteTransfer(cmd *cobra.Command, targetEnvironment string, options transfer.Options, fn func(worker *transfer.Worker, workdir string)) error {
	ctx := context.WithValue(cmd.Context(), appKey, a)

	env, dialer, err := a.loader(ctx, targetEnvironment)
	if err != nil {
		return err
	}

	env.GeneratedPasswordTimeout = a.PamTTL

	option := a.Client.Option()
	option.DialFunc = dialer

	targetClient, err := iron.New(cmd.Context(), env, option)
	if err != nil {
		return err
	}

	worker := transfer.New(a.API, a.API, options)
	worker.RemoteIndexPool = targetClient.API
	worker.RemoteTransferPool = targetClient.API

	workdir := env.WorkingDirectory
	if workdir == "" {
		home := fmt.Sprintf("/%s/home/%s", env.Zone, env.Username)
		if _, err := targetClient.GetCollection(cmd.Context(), home); err == nil {
			workdir = home
		} else {
			workdir = fmt.Sprintf("/%s", env.Zone)
		}
	}

	fn(worker, workdir)

	return errors.Join(worker.Wait(), targetClient.Close())
}

func (a *App) create() *cobra.Command {
	return &cobra.Command{
		Use:               "create <target path>",
		Short:             "Create a data object without content",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.CompleteArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			mode := api.O_CREAT | api.O_WRONLY | api.O_EXCL

			h, err := a.CreateDataObject(cmd.Context(), a.Path(args[0]), mode)
			if err != nil {
				return err
			}

			return h.Close()
		},
	}
}

const timeFlag = "time"

const unixTimeFlag = "unix-time"

func (a *App) touch() *cobra.Command {
	var (
		t             time.Time
		u             int64
		replicaNumber int
	)

	now := time.Now().Truncate(time.Second)

	cmd := &cobra.Command{
		Use:               "touch <path>",
		Short:             "Touch a data object or collection",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.CompleteArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			selectedReplica, hasReplica, err := selectedReplicaNumber(cmd, replicaNumber)
			if err != nil {
				return err
			}

			if cmd.Flags().Changed(timeFlag) && cmd.Flags().Changed(unixTimeFlag) {
				return errors.New("cannot specify both --" + timeFlag + " and --" + unixTimeFlag)
			}

			if cmd.Flags().Changed(unixTimeFlag) {
				t = time.Unix(u, 0)
			} else if !cmd.Flags().Changed(timeFlag) {
				t = time.Now().Truncate(time.Second)
			}

			path := a.Path(args[0])

			if hasReplica {
				return a.touchReplica(cmd.Context(), path, t, selectedReplica)
			}

			return a.touchOrCreate(cmd.Context(), path, t)
		},
	}

	formats := []string{
		time.RFC3339,
	}

	cmd.Flags().TimeVarP(&t, timeFlag, "t", now, formats, "Time to set as modification time in RFC3339 format")
	cmd.Flags().Int64Var(&u, unixTimeFlag, now.Unix(), "Unix timestamp")
	addReplicaFlag(cmd, &replicaNumber)

	return cmd
}

func (a *App) touchOrCreate(ctx context.Context, path string, t time.Time) error {
	_, err := a.GetRecord(ctx, path)
	if err != nil && errors.Is(err, os.ErrNotExist) {
		h, err := a.OpenDataObject(ctx, path, api.O_CREAT|api.O_EXCL|api.O_RDWR)
		if err != nil {
			return err
		}

		if err := h.Touch(t); err != nil {
			defer h.Close()

			return err
		}

		return h.Close()
	} else if err != nil {
		return err
	}

	return a.ModifyModificationTime(ctx, path, t)
}

func (a *App) touchReplica(ctx context.Context, path string, t time.Time, replicaNumber int) error {
	record, err := a.GetRecord(ctx, path)
	if err != nil {
		return err
	}

	if err := validateReplicaRecord(path, record, replicaNumber); err != nil {
		return err
	}

	h, err := a.API.WithReplicaNumber(replicaNumber).OpenDataObject(ctx, path, api.O_RDWR)
	if err != nil {
		return err
	}

	if err := h.Touch(t); err != nil {
		return errors.Join(err, h.Close())
	}

	return h.Close()
}

func (a *App) checksum() *cobra.Command {
	var replicaNumber int

	cmd := &cobra.Command{
		Use:               "checksum <object path>",
		Short:             "Compute or get the checksum of a file",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.CompleteArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			selectedReplica, hasReplica, err := selectedReplicaNumber(cmd, replicaNumber)
			if err != nil {
				return err
			}

			api := a.API
			if hasReplica {
				api = a.API.WithReplicaNumber(selectedReplica)
			}

			checksum, err := api.Checksum(cmd.Context(), a.Path(args[0]), false)
			if err != nil {
				return err
			}

			fmt.Fprintf(cmd.OutOrStdout(), "%s\n", hex.EncodeToString(checksum))

			return nil
		},
	}

	addReplicaFlag(cmd, &replicaNumber)

	return cmd
}

func (a *App) checksums() *cobra.Command {
	var compute, verify bool

	cmd := &cobra.Command{
		Use:               "checksums <collection path>",
		Short:             "Compute all checksums of objects in a collection and all subcollections",
		Long:              `Compute the missing checksums of all replicas in a collection and all subcollections. This command will skip replicas that already have a checksum.`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.CompleteArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !compute && !verify {
				return errors.New("at least one of --compute or --verify must be set")
			}

			path := a.Path(args[0])

			opts := transfer.Options{
				MaxQueued:  10000,
				MaxThreads: 1,
				Output:     cmd.OutOrStdout(),
			}
			flags := transfer.Flags{
				IntegrityChecksums: compute,
				CompareChecksums:   verify,
			}

			return a.RunWorker(opts, func(worker *transfer.Worker) {
				worker.ComputeChecksums(cmd.Context(), path, flags)
			})
		},
	}

	cmd.Flags().BoolVar(&compute, "compute", false, "Compute missing checksums")
	cmd.Flags().BoolVar(&verify, "verify", false, "Verify existing checksums")

	return cmd
}

var (
	ErrAmbiguousTarget   = errors.New("ambiguous command, please specify a target collection or directory with a trailing slash")
	ErrInvalidRemoteName = errors.New("remote name contains path separators or traversal components")
)

const uploadDescription = `Upload a file or directory to the target path.
This command will compare the source and target, and only upload the missing parts.
It can be repeated to keep the target up to date.
Use --replica to write to a specific replica of an existing data object; this
option is not available for directory uploads or new objects.

When uploading a directory, the target collection must end in a slash to avoid ambiguity.
If the source directory ends in a slash, files underneath will be placed directly
in the target collection. Otherwise, a subcollection with the same name will be created.

--newer, --delete, --checksum, --include, --ignore and --no-update-in-place apply only 
to collection copies.`

func (a *App) upload() *cobra.Command {
	opts := transfer.Options{
		MaxQueued: 10000,
	}
	flags := transfer.Flags{SyncModTime: true}

	var replicaNumber int

	examples := []string{
		"  " + a.name + " upload /local/file.txt",
		"  " + a.name + " upload /local/file.txt /path/to/collection/file.txt",
		"  " + a.name + " upload /local/file.txt /path/to/collection/",
		"  " + a.name + " upload /local/folder",
		"  " + a.name + " upload /local/folder /path/to/collection/            (upload local folder to target collection as a subcollection)",
		"  " + a.name + " upload /local/folder/ /path/to/collection/           (upload local folder contents to target collection)",
	}

	cmd := &cobra.Command{
		Use:               "upload <local file> [target path]",
		Aliases:           []string{uploadAlias},
		Short:             "Upload a local file or directory to the destination path",
		Long:              uploadDescription,
		Example:           strings.Join(examples, "\n"),
		Args:              cobra.RangeArgs(1, 2),
		ValidArgsFunction: a.CompleteArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.runUpload(cmd, args, opts, &flags, replicaNumber)
		},
	}

	addTransferFlags(cmd, &flags)
	addTransferOptionFlags(cmd, &opts)
	cmd.Flags().BoolVarP(&flags.SkipTrash, "delete-skip-trash", "S", false, "Do not move to trash when deleting")
	cmd.Flags().BoolVar(&flags.DisableUpdateInPlace, "no-update-in-place", false, "Do not update objects in place, delete old versions first")
	addReplicaFlag(cmd, &replicaNumber)

	return cmd
}

func (a *App) runUpload(cmd *cobra.Command, args []string, opts transfer.Options, flags *transfer.Flags, replicaNumber int) error {
	flags.ReplicaNumber = nil

	paths, err := a.uploadPaths(args)
	if err != nil {
		return err
	}

	selectedReplica, hasReplica, err := selectedReplicaNumber(cmd, replicaNumber)
	if err != nil {
		return err
	}

	if hasReplica {
		if paths.directory {
			return errors.New("--replica can only be used when uploading a single data object")
		}

		if err := a.validateExistingReplica(cmd.Context(), paths.target, selectedReplica); err != nil {
			return err
		}

		flags.ReplicaNumber = &selectedReplica
	}

	opts.Output = cmd.OutOrStdout()

	return a.RunWorker(opts, func(worker *transfer.Worker) {
		paths.upload(cmd.Context(), worker, *flags)
	})
}

func envList(varName string) []string {
	if value, ok := os.LookupEnv(varName); ok {
		return strings.Split(value, ",")
	}

	return nil
}

const downloadDescription = `Download a data object or a collection to the local path.
This command will compare the source and target, and only download the missing parts.
It can be repeated to keep the target up to date.
Use --replica to read a specific replica of one data object; this option is not
available for collection downloads.

When downloading a collection, the target folder must end in a slash to avoid ambiguity.
If the source collection ends in a slash, files underneath will be placed directly
in the target folder. Otherwise, a subfolder with the same name will be created.

--newer, --delete, --checksum, --include and --ignore apply only to collection copies.`

func (a *App) download() *cobra.Command {
	opts := transfer.Options{
		MaxQueued: 10000,
	}
	flags := transfer.Flags{SyncModTime: true}

	var replicaNumber int

	examples := []string{
		a.name + " download /path/to/collection/file.txt",
		a.name + " download /path/to/collection/file.txt /local/file.txt",
		a.name + " download /path/to/collection/file.txt /local/folder/",
		a.name + " download /path/to/collection",
		a.name + " download /path/to/collection /local/folder/",
		a.name + " download /path/to/collection/ /local/folder/",
	}

	cmd := &cobra.Command{
		Use:               "download <path> [local file]",
		Aliases:           []string{downloadAlias},
		Short:             "Download a data object or a collection to the local path",
		Long:              downloadDescription,
		Example:           strings.Join(examples, "\n"),
		Args:              cobra.RangeArgs(1, 2),
		ValidArgsFunction: a.CompleteArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			flags.ReplicaNumber = nil

			paths, err := a.downloadPaths(cmd.Context(), args)
			if err != nil {
				return err
			}

			selectedReplica, hasReplica, err := selectedReplicaNumber(cmd, replicaNumber)
			if err != nil {
				return err
			}

			if hasReplica {
				if paths.directory {
					return errors.New("--replica can only be used when downloading a single data object")
				}

				flags.ReplicaNumber = &selectedReplica
			}

			opts.Output = cmd.OutOrStdout()

			return a.RunWorker(opts, func(worker *transfer.Worker) {
				paths.download(cmd.Context(), worker, flags)
			})
		},
	}

	addTransferFlags(cmd, &flags)
	addTransferOptionFlags(cmd, &opts)
	addReplicaFlag(cmd, &replicaNumber)

	return cmd
}

func addTransferOptionFlags(cmd *cobra.Command, opts *transfer.Options) {
	cmd.Flags().IntVar(&opts.MaxThreads, "threads", 5, "Number of transfer threads to use")
	cmd.Flags().BoolVar(&opts.DryRun, dryrunOption, false, "Only print actions without transferring or deleting files. Server-side checksums may still be computed and stored.")
}

const replicaFlagName = "replica"

func addReplicaFlag(cmd *cobra.Command, replicaNumber *int) {
	cmd.Flags().IntVar(replicaNumber, replicaFlagName, 0, "Select a data-object replica by its zero-based number")
}

func selectedReplicaNumber(cmd *cobra.Command, replicaNumber int) (int, bool, error) {
	if !cmd.Flags().Changed(replicaFlagName) {
		return 0, false, nil
	}

	if replicaNumber < 0 {
		return 0, false, fmt.Errorf("--%s must be a non-negative replica number", replicaFlagName)
	}

	return replicaNumber, true, nil
}

func validateReplicaRecord(path string, record api.Record, replicaNumber int) error {
	if record == nil || record.Type() != api.DataObjectType {
		return fmt.Errorf("--%s can only be used with an existing data object", replicaFlagName)
	}

	object, ok := record.Sys().(*api.DataObject)
	if !ok {
		return fmt.Errorf("--%s cannot select a replica for %s", replicaFlagName, path)
	}

	for _, replica := range object.Replicas {
		if replica.Number == replicaNumber {
			return nil
		}
	}

	return fmt.Errorf("replica %d does not exist for %s", replicaNumber, path)
}

func (a *App) validateExistingReplica(ctx context.Context, path string, replicaNumber int) error {
	record, err := a.GetRecord(ctx, path)
	if errors.Is(err, os.ErrNotExist) {
		return errors.New("--replica requires an existing data object")
	}

	if err != nil {
		return err
	}

	return validateReplicaRecord(path, record, replicaNumber)
}

func addTransferFlags(cmd *cobra.Command, opts *transfer.Flags) {
	flags := cmd.Flags()
	flags.BoolVar(&opts.Exclusive, "exclusive", false, "Do not overwrite existing files (fail for a single file; skip existing files when transferring a directory or collection)")
	flags.BoolVar(&opts.OnlyIfNewer, "newer", false, "Only transfer newer files (applies only to directories and collections)")
	flags.BoolVar(&opts.Delete, "delete", false, "Delete destination files that no longer exist in the source (applies only to directories and collections)")
	flags.BoolVar(&opts.CompareChecksums, "checksum", false, "Compare checksums to skip identical files (applies only to directories and collections)")
	flags.BoolVar(&opts.IntegrityChecksums, "verify-checksum", false, "Verify checksums after transferring files")

	syncModTimeDescription := "Set destination modification times to match source files."
	if opts.SyncModTime {
		syncModTimeDescription += " Disable with --sync-modtime=false."
	}

	flags.BoolVar(&opts.SyncModTime, "sync-modtime", opts.SyncModTime, syncModTimeDescription)
	flags.StringSliceVar(&opts.FilterPatterns, "include", envList("IRON_INCLUDE"), "Comma-separated patterns matching regular file names, not full paths (directories and collections only). Defaults to IRON_INCLUDE; includes all files if unset.")
	flags.StringSliceVar(&opts.IgnorePatterns, "ignore", envList("IRON_IGNORE"), "Comma-separated patterns matching file or directory names, not full paths (directories and collections only). Overrides --include; defaults to IRON_IGNORE.")
}

func localPathEndsWithSeparator(path string) bool {
	return strings.HasSuffix(path, "/") || strings.HasSuffix(path, string(os.PathSeparator))
}

func (a *App) cat() *cobra.Command {
	var (
		maxThreads    int
		replicaNumber int
	)

	cmd := &cobra.Command{
		Use:               "cat <object path>",
		Short:             "Stream a data object to stdout",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.CompleteArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			selectedReplica, hasReplica, err := selectedReplicaNumber(cmd, replicaNumber)
			if err != nil {
				return err
			}

			source := a.Path(args[0])

			var output io.Writer

			if !term.IsTerminal(int(os.Stdout.Fd())) {
				output = cmd.ErrOrStderr()
			}

			return a.RunWorker(transfer.Options{
				MaxThreads: maxThreads,
				Output:     output,
			}, func(worker *transfer.Worker) {
				var replicaNumber *int

				if hasReplica {
					replicaNumber = &selectedReplica
				}

				worker.ToStreamWithReplicaNumber(cmd.Context(), source, cmd.OutOrStdout(), source, replicaNumber)
			})
		},
	}

	cmd.Flags().IntVar(&maxThreads, "threads", 5, "Number of download threads to use")
	addReplicaFlag(cmd, &replicaNumber)

	return cmd
}

func (a *App) head() *cobra.Command {
	var n, replicaNumber int

	cmd := &cobra.Command{
		Use:               "head <object path>",
		Short:             "Print the first lines of a data object to stdout",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.CompleteArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			selectedReplica, hasReplica, err := selectedReplicaNumber(cmd, replicaNumber)
			if err != nil {
				return err
			}

			source := a.Path(args[0])

			objectAPI := a.API
			if hasReplica {
				objectAPI = a.API.WithReplicaNumber(selectedReplica)
			}

			f, err := objectAPI.OpenDataObject(cmd.Context(), source, api.O_RDONLY)
			if err != nil {
				return err
			}

			defer f.Close()

			r := bufio.NewReader(f)

			for range n {
				payload, err := r.ReadBytes('\n')

				_, err2 := cmd.OutOrStdout().Write(payload)

				if errors.Is(err, io.EOF) {
					break
				} else if err != nil {
					return err
				}

				if err2 != nil {
					return err2
				}
			}

			return nil
		},
	}

	cmd.Flags().IntVar(&n, "lines", 10, "Number of lines to print")
	addReplicaFlag(cmd, &replicaNumber)

	return cmd
}

var saveDescription = `Stream the standard input to a data object.
If the data object does not exist, it will be created.
Use '--append' to append to an existing data object.`

func (a *App) save() *cobra.Command {
	var (
		appendFlag    bool
		maxThreads    int
		replicaNumber int
	)

	eofMessage := "Press Ctrl+D to end input"

	if runtime.GOOS == "windows" {
		eofMessage = "Press Ctrl+Z followed by Enter to end input"
	}

	examples := []string{
		"  Read from standard input (" + eofMessage + "):\n\t" + a.name + " save object.txt",
		"  Pipe from other command (does not work inside `" + a.name + " shell`):\n\techo Test | " + a.name + " save --append object.txt",
		"  Write both to irods and standard output:\n\techo Test | " + a.name + " tee object.txt",
	}

	cmd := &cobra.Command{
		Use:               "save <object path>",
		Aliases:           []string{"tee"},
		Short:             "Stream the standard input to a data object.",
		Long:              saveDescription,
		Example:           strings.Join(examples, "\n"),
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.CompleteArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			selectedReplica, hasReplica, err := selectedReplicaNumber(cmd, replicaNumber)
			if err != nil {
				return err
			}

			target := a.Path(args[0])
			if hasReplica {
				if err := a.validateExistingReplica(cmd.Context(), target, selectedReplica); err != nil {
					return err
				}
			}

			var replicaNumber *int

			if hasReplica {
				replicaNumber = &selectedReplica
			}

			return a.runSave(cmd, target, appendFlag, maxThreads, eofMessage, replicaNumber)
		},
	}

	cmd.Flags().BoolVarP(&appendFlag, "append", "a", false, "Append to existing data object")
	cmd.Flags().IntVar(&maxThreads, "threads", 5, "Number of upload threads to use")
	addReplicaFlag(cmd, &replicaNumber)

	return cmd
}

func (a *App) runSave(cmd *cobra.Command, target string, appendFlag bool, maxThreads int, eofMessage string, replicaNumber *int) error {
	if a.inShell {
		fmt.Fprintf(cmd.OutOrStdout(), "[%s]\n", eofMessage)
	}

	var output io.Writer

	if !term.IsTerminal(int(os.Stdin.Fd())) {
		output = cmd.ErrOrStderr()
	}

	input := cmd.InOrStdin()
	if cmd.CalledAs() == "tee" {
		input = io.TeeReader(input, cmd.OutOrStdout())
	}

	return a.RunWorker(transfer.Options{
		MaxThreads: maxThreads,
		Output:     output,
	}, func(worker *transfer.Worker) {
		flags := transfer.Flags{ReplicaNumber: replicaNumber}

		worker.FromStream(cmd.Context(), target, input, target, appendFlag, flags)
	})
}

var chmodDescription = `Modify access to data objects and collections.

By default, the original creator of a data object has 'own' permission.

The iRODS Permission Model is linear with 10 levels.
Access levels can be specified both to data objects and collections.
A granted access level also includes access to all lower levels.

    'own'
    'delete_object'
    'modify_object' (= 'write')
    'create_object'
    'delete_metadata'
    'modify_metadata'
    'create_metadata'
    'read_object'   (= 'read')
    'read_metadata'
    'null'

The iRODS Permission Model allows for multiple ownership.
Granting 'own' to another user or group will allow them to grant
permission to and revoke permission from others (including you).

Setting the access level to 'null' will remove access for that user or group.

Example Operations requiring permissions:

    irm - requires 'delete_object' or greater
    imv - requires 'delete_object' or greater, due to removal of old name
    iput - requires 'modify_object' or greater
    iget - requires 'read_object' or greater`

func (a *App) chmod() *cobra.Command {
	var recursive bool

	cmd := &cobra.Command{
		Use:   "chmod <access level> <user or group> <path>",
		Short: "Change permissions",
		Long:  chmodDescription,
		Args:  cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.ModifyAccess(cmd.Context(), a.Path(args[2]), args[1], args[0], recursive)
		},
	}

	cmd.Flags().BoolVarP(&recursive, "recursive", "r", false, "Change permissions recursively")

	return cmd
}

const inheritDescription = `Change permission inheritance for a collection.

The inherit/noinherit form sets or clears the inheritance attribute of
a collection. When collections have this attribute set,
new data objects and subcollections added to the collection inherit the
access permissions (ACLs) of the collection. 

The inherit status is shown by the + symbol when listing collections.`

func (a *App) inherit() *cobra.Command {
	var recursive, inherit bool

	examples := []string{
		"  Enable inheritance for a collection:\n\t" + a.name + " inherit collection",
		"  Disable inheritance for a collection:\n\t" + a.name + " inherit --enable=false collection",
	}

	cmd := &cobra.Command{
		Use:     "inherit <collection path>",
		Short:   "Change permission inheritance",
		Long:    inheritDescription,
		Example: strings.Join(examples, "\n"),
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.SetCollectionInheritance(cmd.Context(), a.Path(args[0]), inherit, recursive)
		},
	}

	cmd.Flags().BoolVarP(&recursive, "recursive", "r", false, "Change inheritance recursively")
	cmd.Flags().BoolVar(&inherit, "enable", true, "Enable inheritance")

	return cmd
}

var listDescription = `List the contents of a collection or information about a data object.

The column STATUS shows for collections whether ACL inheritance is enabled (+).
For data objects it indicates the status of the replicas, as follows:

	✔	Good up-to-date replica
	✘	Stale replica
	⚿	Replica is write-locked, i.e. a process is currently writing to it
		or an earlier process did not finish properly.
	…	Replica is in intermediate state, another replica is write-locked.`

var columnsDisplayDescription = "Columns to display. Available options: creator, size, date, status, name, checksum, all."

var replicaDescription = "Show replica resource hierarchies"

func (a *App) list() *cobra.Command { //nolint:funlen
	var (
		jsonFormat, listACL, listMeta, listReplica bool
		columns                                    []string
		orderBySizes, orderByModifiedAt, reversed  bool
	)

	defaultColumns := []string{"creator", "size", "date", "status", "name"}

	cmd := &cobra.Command{
		Use:               "ls <collection path>",
		Aliases:           []string{"list"},
		Short:             "List the contents of a collection or information about a data object",
		Long:              listDescription,
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: a.CompleteArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				args = []string{"."}
			}

			dir := a.Path(args[0])

			hideColumns, err := hiddenColumns(columns, defaultColumns, "creator", "size", "date", "status", "checksum", "name")
			if err != nil {
				return err
			}

			hideColumns = hideReplicaColumns(hideColumns, listReplica)

			var printer Printer = &TablePrinter{
				Writer: &tabwriter.TabWriter{
					Writer:      cmd.OutOrStdout(),
					HideColumns: hideColumns,
				},
				Zone: a.Zone,
			}

			if jsonFormat {
				printer = &JSONPrinter{
					Writer: cmd.OutOrStdout(),
				}
			}

			if orderBySizes || orderByModifiedAt || reversed {
				printer = &Reorder{
					Printer: printer,
					Compare: compareFunc(orderBySizes, orderByModifiedAt, reversed),
				}
			}

			printer.Setup(listACL, listMeta, listReplica)

			defer printer.Flush()

			return a.Walk(cmd.Context(), dir, listFunc(dir, printer), walkOptions(listACL, listMeta)...)
		},
	}

	cmd.Flags().BoolVar(&jsonFormat, "json", false, "Output as JSON")
	cmd.Flags().BoolVarP(&listACL, "acl", "a", false, "List ACLs")
	cmd.Flags().BoolVarP(&listMeta, "meta", "m", false, "List metadata")
	cmd.Flags().BoolVar(&listReplica, "replica", false, replicaDescription)
	cmd.Flags().StringSliceVar(&columns, "columns", defaultColumns, columnsDisplayDescription)
	cmd.Flags().BoolVarP(&orderBySizes, "order-by-sizes", "S", false, "Order the listing by sizes, largest first")
	cmd.Flags().BoolVarP(&orderByModifiedAt, "order-by-modification-time", "t", false, "Order the listing by modification time, newest first")
	cmd.Flags().BoolVarP(&reversed, "reverse-order", "r", false, "Reverse the order of the listing")

	return cmd
}

func listFunc(dir string, printer Printer) func(path string, record api.Record, err error) error {
	return func(path string, record api.Record, err error) error {
		if err != nil {
			return err
		}

		if path == dir && record.IsDir() {
			return api.SkipSubDirs
		}

		printer.Print(record.Name(), record)

		if record.IsDir() {
			return api.SkipDir
		}

		return nil
	}
}

func compareFunc(bySize, byModified, largestLast bool) func(a, b api.Record) int {
	reverse := -1

	if largestLast {
		reverse = 1
	}

	return func(a, b api.Record) int {
		if bySize {
			if compare := cmp.Compare(a.Size(), b.Size()); compare != 0 {
				return compare * reverse
			}
		}

		if byModified {
			if compare := a.ModTime().Compare(b.ModTime()); compare != 0 {
				return compare * reverse
			}
		}

		return strings.Compare(a.Name(), b.Name()) * reverse
	}
}

func walkOptions(listACL, listMeta bool) []api.WalkOption {
	var opts []api.WalkOption

	if listACL {
		opts = append(opts, api.FetchAccess)
	}

	if listMeta {
		opts = append(opts, api.FetchMetadata)
	}

	return opts
}

func hiddenColumns(columns, defaultColumns []string, available ...string) ([]int, error) {
	if slices.Contains(columns, "all") {
		if len(columns) > 1 {
			return nil, fmt.Errorf("cannot use 'all' with other columns")
		}

		return nil, nil
	}

	selection := columns

	if strings.ContainsAny(strings.Join(columns, ""), "+-") {
		selection = hiddenColumnsSelection(columns, defaultColumns)
	}

	for _, col := range selection {
		if !slices.Contains(available, col) {
			return nil, fmt.Errorf("unknown column: %s", col)
		}
	}

	var hidden []int

	for i, col := range available {
		if !slices.Contains(selection, col) {
			hidden = append(hidden, i)
		}
	}

	return hidden, nil
}

// statusColumnIndex and checksumColumnIndex are the positions of the STATUS and
// CHECKSUM columns in the standard "creator,size,date,status,checksum,name"
// column list. When replicas are shown these values move into the per-replica
// subtable, so the corresponding main columns are hidden.
const (
	statusColumnIndex   = 3
	checksumColumnIndex = 4
)

// hideReplicaColumns hides the STATUS and CHECKSUM main columns when replicas
// are listed, since those values are then shown per replica in the subtable.
func hideReplicaColumns(hidden []int, listReplica bool) []int {
	if !listReplica {
		return hidden
	}

	for _, idx := range []int{statusColumnIndex, checksumColumnIndex} {
		if !slices.Contains(hidden, idx) {
			hidden = append(hidden, idx)
		}
	}

	return hidden
}

func hiddenColumnsSelection(columns, defaultColumns []string) []string {
	selection := slices.Clone(defaultColumns)

	for _, col := range columns {
		if col, del := strings.CutPrefix(col, "-"); del {
			if idx := slices.Index(selection, col); idx >= 0 {
				selection = slices.Delete(selection, idx, idx+1)
			}

			continue
		}

		selection = append(selection, strings.TrimPrefix(col, "+"))
	}

	return selection
}

func (a *App) tree() *cobra.Command {
	var (
		jsonFormat bool
		maxDepth   int
		columns    []string
	)

	defaultColumns := []string{"name"}

	cmd := &cobra.Command{
		Use:               "tree <collection path>",
		Short:             "Print the full tree structure beneath a collection",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: a.CompleteArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				args = []string{"."}
			}

			dir := a.Path(args[0])

			hideColumns, err := hiddenColumns(columns, defaultColumns, "creator", "size", "date", "status", "checksum", "name")
			if err != nil {
				return err
			}

			var printer Printer = &TablePrinter{
				Writer: &tabwriter.StreamWriter{
					Writer:       cmd.OutOrStdout(),
					ColumnWidths: []int{20, 8, 13, 6, 64},
					HideColumns:  hideColumns,
				},
				Zone: a.Zone,
			}

			if jsonFormat {
				printer = &JSONPrinter{
					Writer: cmd.OutOrStdout(),
				}
			}

			printer.Setup(false, false, false)

			defer printer.Flush()

			opts := []api.WalkOption{api.LexographicalOrder}

			if maxDepth < 0 {
				opts = append(opts, api.NoSkip)
			}

			return a.Walk(cmd.Context(), dir, treeFunc(dir, printer, maxDepth, jsonFormat), opts...)
		},
	}

	cmd.Flags().IntVarP(&maxDepth, "max-depth", "d", -1, "Max depth")
	cmd.Flags().BoolVar(&jsonFormat, "json", false, "Output as JSON (no indentation)")
	cmd.Flags().StringSliceVar(&columns, "columns", defaultColumns, columnsDisplayDescription)

	return cmd
}

func treeFunc(dir string, printer Printer, maxDepth int, jsonFormat bool) func(path string, record api.Record, err error) error {
	var lastPath string

	return func(path string, record api.Record, err error) error {
		if err != nil {
			return err
		}

		if api.ComparePaths(lastPath, path) >= 0 {
			return fmt.Errorf("walk did not return paths in lexicographical order: %s came after %s", path, lastPath)
		}

		lastPath = path

		depth := strings.Count(strings.TrimPrefix(path, dir), "/")

		printer.Print(indentString(path, depth, jsonFormat), record)

		if !record.IsDir() || maxDepth < 0 || depth < maxDepth-1 {
			return nil
		}

		if depth == maxDepth-1 {
			return api.SkipSubDirs
		}

		return api.SkipDir
	}
}

func indentString(s string, depth int, jsonFormat bool) string {
	if jsonFormat {
		return s
	}

	return fmt.Sprintf("%s%s", strings.Repeat("  ", depth), s)
}

func (a *App) find() *cobra.Command { //nolint:funlen
	var (
		jsonFormat, listACL, listMeta, listReplica bool
		columns                                    []string
	)

	defaultColumns := []string{"creator", "size", "date", "status", "name"}

	cmd := &cobra.Command{
		Use:               "find <collection path>",
		Aliases:           []string{"search"},
		Short:             "Find collections or data objects based on globs",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: a.CompleteArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				args = []string{"."}
			}

			pattern := a.Path(args[0])

			hideColumns, err := hiddenColumns(columns, defaultColumns, "creator", "size", "date", "status", "checksum", "name")
			if err != nil {
				return err
			}

			hideColumns = hideReplicaColumns(hideColumns, listReplica)

			var printer Printer = &TablePrinter{
				Writer: &tabwriter.TabWriter{
					Writer:      cmd.OutOrStdout(),
					HideColumns: hideColumns,
				},
				Zone: a.Zone,
			}

			if jsonFormat {
				printer = &JSONPrinter{
					Writer: cmd.OutOrStdout(),
				}
			}

			printer.Setup(listACL, listMeta, listReplica)

			defer printer.Flush()

			walkFn := findFunc(printer)
			if listACL || listMeta {
				walkFn = func(path string, record api.Record, err error) error {
					if err == nil {
						record, err = a.GetRecord(cmd.Context(), path, walkOptions(listACL, listMeta)...)
					}

					return findFunc(printer)(path, record, err)
				}
			}

			return a.Glob(cmd.Context(), a.Workdir, pattern, walkFn)
		},
	}

	cmd.Flags().BoolVar(&jsonFormat, "json", false, "Output as JSON")
	cmd.Flags().BoolVar(&listACL, "acl", false, "Include ACLs")
	cmd.Flags().BoolVar(&listMeta, "meta", false, "Include metadata")
	cmd.Flags().BoolVar(&listReplica, "replica", false, replicaDescription)
	cmd.Flags().StringSliceVar(&columns, "columns", defaultColumns, columnsDisplayDescription)

	return cmd
}

func findFunc(printer Printer) func(path string, record api.Record, err error) error {
	return func(path string, record api.Record, err error) error {
		if err != nil {
			return err
		}

		printer.Print(path, record)

		return nil
	}
}

func (a *App) meta() *cobra.Command {
	meta := &cobra.Command{
		Use:   "meta",
		Short: "Run a metadata command",
	}

	meta.AddCommand(
		a.metals(),
		a.metaop("add", "Add a single metadata triplet", func(client *api.API) func(context.Context, string, api.ObjectType, api.Metadata) error {
			return client.AddMetadata
		}),
		a.metaop("rm", "Delete a single metadata triplet", func(client *api.API) func(context.Context, string, api.ObjectType, api.Metadata) error {
			return client.RemoveMetadata
		}),
		a.metaop("set", "Set a metadata triplet and remove old metadata with the same key", func(client *api.API) func(context.Context, string, api.ObjectType, api.Metadata) error {
			return client.SetMetadata
		}),
		a.metaunset(),
	)

	return meta
}

func (a *App) metals() *cobra.Command {
	return &cobra.Command{
		Use:               "ls <path>",
		Short:             "List metadata",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.CompleteArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			path := a.Path(args[0])

			stat, err := a.GetRecord(cmd.Context(), path, api.FetchMetadata)
			if err != nil {
				return err
			}

			out := &tabwriter.TabWriter{
				Writer: cmd.OutOrStdout(),
			}

			defer out.Flush()

			fmt.Fprintf(out, "%sKEY\tVALUE\tUNITS%s\n", Bold, Reset)

			for _, m := range stat.Metadata() {
				fmt.Fprintf(out, "%s\t%s\t%s\n", EscapeString(m.Name), EscapeString(m.Value), EscapeString(m.Units))
			}

			return nil
		},
	}
}

func (a *App) metaop(op, description string, fn func(*api.API) func(context.Context, string, api.ObjectType, api.Metadata) error) *cobra.Command {
	return &cobra.Command{
		Use:               op + " <path> <key> <value> [units]",
		Short:             description,
		Args:              cobra.RangeArgs(3, 4),
		ValidArgsFunction: a.CompleteArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) < 4 {
				args = append(args, "")
			}

			path := a.Path(args[0])

			stat, err := a.GetRecord(cmd.Context(), path)
			if err != nil {
				return err
			}

			name, err := a.Unescape(args[1])
			if err != nil {
				return err
			}

			value, err := a.Unescape(args[2])
			if err != nil {
				return err
			}

			units, err := a.Unescape(args[3])
			if err != nil {
				return err
			}

			return fn(a.Client.API)(cmd.Context(), path, stat.Type(), api.Metadata{
				Name: name, Value: value, Units: units,
			})
		},
	}
}

func (a *App) metaunset() *cobra.Command {
	return &cobra.Command{
		Use:               "unset <path> <key>",
		Short:             "Remove all metadata triplets with the given key",
		Args:              cobra.ExactArgs(2),
		ValidArgsFunction: a.CompleteArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			path := a.Path(args[0])

			stat, err := a.GetRecord(cmd.Context(), path, api.FetchMetadata)
			if err != nil {
				return err
			}

			keyToRemove, err := a.Unescape(args[1])
			if err != nil {
				return err
			}

			toremove := []api.Metadata{}

			for _, triplet := range stat.Metadata() {
				if triplet.Name == keyToRemove {
					toremove = append(toremove, triplet)
				}
			}

			return a.Client.ModifyMetadata(cmd.Context(), path, stat.Type(), nil, toremove)
		},
	}
}

func (a *App) pwd() *cobra.Command {
	return &cobra.Command{
		Use:   "pwd",
		Short: "Print the current working directory",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Fprintln(cmd.OutOrStdout(), a.Workdir)
		},
	}
}

func (a *App) cd() *cobra.Command {
	return &cobra.Command{
		Use:               "cd <collection path>",
		Short:             "Change the current working directory",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: a.CompleteArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				args = []string{"/" + a.Zone}
			}

			target := a.Path(args[0])

			// Check if the target is a collection
			if _, err := a.GetCollection(cmd.Context(), target); err != nil {
				return err
			}

			a.Workdir = target

			if a.persistWorkdir != nil {
				return a.persistWorkdir(cmd.Context(), a.Environment, a.Workdir)
			}

			return nil
		},
	}
}

func (a *App) local() *cobra.Command { //nolint:funlen
	local := &cobra.Command{
		Use:   "local",
		Short: "Run a local command",
	}

	local.AddCommand(
		&cobra.Command{
			Use:   "pwd",
			Short: "Print the local working directory",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				dir, err := os.Getwd()
				if err != nil {
					return err
				}

				fmt.Fprintln(cmd.OutOrStdout(), dir)

				return nil
			},
		},
		&cobra.Command{
			Use:               "cd <local directory>",
			Short:             "Change the local working directory",
			Args:              cobra.MaximumNArgs(1),
			ValidArgsFunction: a.CompleteArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				if len(args) == 0 {
					args = []string{os.Getenv("HOME")}
				}

				return os.Chdir(args[0])
			},
		},
		&cobra.Command{
			Use:               "ls [local directory]",
			Short:             "List the local working directory",
			Args:              cobra.MaximumNArgs(1),
			ValidArgsFunction: a.CompleteArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				if len(args) == 0 {
					args = []string{"."}
				}

				entries, err := os.ReadDir(args[0])
				if err != nil {
					return err
				}

				slices.SortFunc(entries, func(a, b os.DirEntry) int {
					return strings.Compare(a.Name(), b.Name())
				})

				for _, entry := range entries {
					name := entry.Name()
					color := NoColor

					if entry.IsDir() {
						name += "/"
						color = Blue
					}

					Fprintcolorln(cmd.OutOrStdout(), color, name)
				}

				return nil
			},
		},
		&cobra.Command{
			Use:   "mkdir <local directory>",
			Short: "Create a local directory",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return os.MkdirAll(args[0], 0o755)
			},
		},
	)

	return local
}

// The main purpose of this command is to test context cancellation
func (a *App) sleep() *cobra.Command {
	return &cobra.Command{
		Use:    "sleep <seconds>",
		Short:  "Sleep for the given number of seconds",
		Args:   cobra.ExactArgs(1),
		Hidden: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			n, err := strconv.ParseFloat(args[0], 64)
			if err != nil {
				return err
			}

			select {
			case <-cmd.Context().Done():
				return cmd.Context().Err()
			case <-time.After(time.Duration(n * float64(time.Second))):
				return nil
			}
		},
	}
}

func (a *App) query() *cobra.Command {
	var jsonFormat bool

	examples := "  Print available column names:\n\t" + a.name + " query\n  Run a query:\n\t" + a.name + " query \"select DATA_NAME, DATA_SIZE\""

	cmd := &cobra.Command{
		Use:     "query [sql]",
		Short:   "Run a generic query",
		Example: examples,
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				columns, err := a.GenericQueryColumns(cmd.Context())
				if err != nil {
					return err
				}

				if jsonFormat {
					return json.NewEncoder(cmd.OutOrStdout()).Encode(columns)
				}

				fmt.Fprintln(cmd.OutOrStdout(), strings.Join(columns, "\n"))

				return nil
			}

			results := a.GenericQuery(args[0]).Execute(cmd.Context())

			defer results.Close()

			if results.Err() != nil {
				return results.Err()
			}

			if jsonFormat {
				return json.NewEncoder(cmd.OutOrStdout()).Encode(results.Rows())
			}

			return printQueryResults(cmd, args, results)
		},
	}

	cmd.Flags().BoolVar(&jsonFormat, "json", false, "Output as JSON ([][]string)")

	return cmd
}

var errNoQueryColumns = errors.New("could not determine the selected columns of the query")

func printQueryResults(cmd *cobra.Command, args []string, results *api.GenericResult) error {
	columns := guessColumns(args[0])
	if len(columns) == 0 {
		return errNoQueryColumns
	}

	out := &tabwriter.TabWriter{
		Writer: cmd.OutOrStdout(),
	}

	defer out.Flush()

	Fprintcolorln(out, Bold, strings.Join(columns, "\t"))

	ptrs := make([]any, len(columns))

	for i := range ptrs {
		ptrs[i] = new(string)
	}

	formatting := strings.Repeat("%s\t", len(columns)-1) + "%s\n"

	for results.Next() {
		if err := results.Scan(ptrs...); err != nil {
			return err
		}

		fmt.Fprintf(out, formatting, resolveValues(ptrs)...)
	}

	return results.Err()
}

func guessColumns(query string) []string {
	var columns []string

	for _, field := range tokenize(query) {
		switch strings.ToLower(field) {
		case "select", "distinct":
		// Ignore
		case "where", "group", "order", "limit", "offset":
			return columns
		default:
			columns = append(columns, field)
		}
	}

	return columns
}

func tokenize(query string) []string {
	var (
		tokens []string
		token  string
		depth  int
	)

	for i := range len(query) {
		switch query[i] {
		case '(':
			depth++
		case ')':
			depth--
		case ',', ' ':
			if depth == 0 && strings.TrimSpace(token) != "" {
				tokens = append(tokens, strings.TrimSpace(token))
				token = ""

				continue
			}

		default:
		}

		token += string(query[i])
	}

	if strings.TrimSpace(token) != "" {
		tokens = append(tokens, strings.TrimSpace(token))
	}

	return tokens
}

func resolveValues(ptrs []any) []any {
	values := make([]any, len(ptrs))

	for i, ptr := range ptrs {
		if casted, ok := ptr.(*string); ok {
			values[i] = *casted
		}
	}

	return values
}

func (a *App) ps() *cobra.Command {
	return &cobra.Command{
		Use:    "ps",
		Short:  "List processes",
		Args:   cobra.NoArgs,
		Hidden: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			result := a.Procs(cmd.Context())

			defer result.Close()

			columns := []string{
				"PROCESS ID",
				"START TIME",
				"PROXY NAME",
				"PROXY ZONE",
				"CLIENT NAME",
				"CLIENT ZONE",
				"REMOTE ADDR",
				"SERVER ADDR",
				"PROGRAM",
			}

			out := &tabwriter.TabWriter{
				Writer: cmd.OutOrStdout(),
			}

			defer out.Flush()

			Fprintcolorln(out, Bold, strings.Join(columns, "\t"))

			values := make([]string, len(columns))
			ptrs := make([]any, len(values))

			for i := range values {
				ptrs[i] = &values[i]
			}

			for result.Next() {
				if err := result.Scan(ptrs...); err != nil {
					return err
				}

				fmt.Fprintf(out, "%s\n", strings.Join(values, "\t"))
			}

			return result.Err()
		},
	}
}

func Fprintcolorln(w io.Writer, color string, args ...any) {
	fmt.Fprintf(w, "%s%s%s\n", color, fmt.Sprint(args...), Reset)
}
