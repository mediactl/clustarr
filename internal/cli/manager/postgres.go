/*
Copyright 2026 The Clustarr Authors.

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU General Public License for more details.

You should have received a copy of the GNU General Public License
along with this program.  If not, see <https://www.gnu.org/licenses/>.
*/

package manager

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/spf13/cobra"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/yaml"

	"github.com/mediactl/clustarr/internal/cli"
	"github.com/mediactl/clustarr/pkg/iptv/tables"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/obs"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/postgres"
	"github.com/mediactl/clustarr/pkg/postgres/cnpg"
)

// postgresOptions are `manager postgres`'s flags.
type postgresOptions struct {
	// File is the declaration (pkg/postgres/cnpg.Declaration) the
	// installer wrote.
	File string
	// Namespace is where the declaration's resources are.
	Namespace string
	// Database and Owner are the manager's own database and the role that
	// owns it: the one the library store, the Live TV rows and the release
	// index are in. An empty Database is a Cluster that holds none of the
	// manager's, declared from its file alone.
	Database, Owner string
	// AddressSecret and AddressKey name the Secret key holding an address
	// of the Cluster's server, read when a Cluster that was there before
	// is asked what it holds. A declare ends only once the key holds one:
	// the manager's own container takes its address from it, by a
	// reference the chart marks optional, so nothing else would hold the
	// manager until the Secret is written.
	AddressSecret, AddressKey string
	// Timeout ends a declare that has waited that long; zero waits for as
	// long as it takes.
	Timeout time.Duration
	// Every is the pause between two looks at what is waited for. A test
	// seam: production leaves it zero, which is the declarer's own five
	// seconds.
	Every time.Duration
	// RESTConfig is the cluster a test declares to; nil is the process's
	// own.
	RESTConfig *rest.Config
}

// newPostgresCommand is `manager postgres` (ADR-0033): the install's own
// PostgreSQL as CloudNativePG resources, made by the manager's binary and
// not by the installer.
//
// It is not the manager: it takes no lease and starts no controller. It
// runs before the manager, as an init container of its pod, so the manager
// starts against a database whose roles, schemas and extensions are there,
// and a first install needs no second step for the operator to be up.
func newPostgresCommand(lo *logging.Options, to *tracing.Options) *cobra.Command {
	o := postgresOptions{
		Namespace:  os.Getenv(cli.EnvNamespace),
		Database:   "clustarr",
		Owner:      "clustarr",
		AddressKey: "uri",
	}
	pg := &cobra.Command{
		Use:   "postgres",
		Short: "The install's PostgreSQL, declared to CloudNativePG",
		Args:  cobra.NoArgs,
	}
	pg.PersistentFlags().StringVar(&o.File, "file", "",
		"The declaration: the Cluster, the roles, the databases and the password Secrets, as the installer wrote them.")
	pg.PersistentFlags().StringVar(&o.Namespace, "namespace", o.Namespace,
		"Namespace the declaration's resources are in. Defaults to $"+cli.EnvNamespace+".")
	pg.PersistentFlags().StringVar(&o.Database, "database", o.Database,
		"The manager's own database: the library store's, the Live TV rows' and the release index's. "+
			"Empty for a Cluster that holds none of the manager's, which is declared from its file alone.")
	pg.PersistentFlags().StringVar(&o.Owner, "owner", o.Owner,
		"The role that owns --database, which is the one the manager connects as.")

	declare := &cobra.Command{
		Use:   "declare",
		Short: "Apply the declaration and wait until CloudNativePG has made it",
		Long: "declare applies the declaration's Cluster, DatabaseRole and Database resources by\n" +
			"server-side apply, makes the password Secrets it names that are not there (or, where\n" +
			"the file says externalSecrets, declares a Password generator and an ExternalSecret for\n" +
			"each and has External Secrets make them), and\n" +
			"returns once every role and database reads applied and the key --address-secret names\n" +
			"holds an address. To what the file says it adds\n" +
			"what the manager's code needs: its database, and the schemas its migrations write.\n\n" +
			"A Cluster it makes is given the manager's schema as init SQL: the migrations written\n" +
			"down, kept in a ConfigMap and named by bootstrap.initdb.postInitApplicationSQLRefs, so\n" +
			"the operator creates the database with the schema in it. A Cluster that was there\n" +
			"before is not given it, and the manager migrates that one as it always did.\n\n" +
			"Where the file says certManager, the Cluster's server certificate is cert-manager's to\n" +
			"issue: declare applies a Certificate for it, and the Issuers it is asked of unless the\n" +
			"file names an Issuer or ClusterIssuer that is there, waits until it is issued, and only\n" +
			"then applies the Cluster, whose spec.certificates names the Secret.\n\n" +
			"It is laid over what is there. An object that declares a role or a database already\n" +
			"is the one applied to, whoever made it. A Cluster that was there before is asked what\n" +
			"it holds: a role or database it holds with no object of its own gets one that changes\n" +
			"nothing the file does not state, and a schema or extension the code needs is left\n" +
			"where it is.\n\n" +
			"It deletes nothing: a role or database taken out of the file stays where it is.\n" +
			"While the operator is not there to take the declaration it tries again.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runPostgresDeclare(cmd.Context(), *lo, *to, o)
		},
	}
	declare.Flags().DurationVar(&o.Timeout, "timeout", 0,
		"Give up after this long. Zero waits for as long as it takes, which is what an init container wants.")
	declare.Flags().StringVar(&o.AddressSecret, "address-secret", "",
		"Secret holding an address of the Cluster's server, which a Cluster that was there before this run is asked "+
			"what it holds with. Any role that can log in will do. The declare ends only once the Secret's key holds "+
			"an address, whoever writes it. Empty declares only over a Cluster this run makes, and waits for no Secret.")
	declare.Flags().StringVar(&o.AddressKey, "address-key", o.AddressKey,
		"Key of --address-secret holding the address, as a URL or a keyword string.")

	render := &cobra.Command{
		Use:   "render",
		Short: "Print the resources declare would apply, and reach no cluster",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runPostgresRender(cmd.OutOrStdout(), o)
		},
	}
	pg.AddCommand(declare, render)
	return pg
}

// managerNeed is what the manager's code needs of its database: the
// schemas its two migrations make (pkg/library and pkg/iptv/tables), and,
// as init SQL, those migrations written down, so that a Cluster made for
// the manager creates its database with the schema in it and the manager's
// start sends none (--postgres-init-sql). The release index's tables are in
// the public schema, which every database has, and are the index agent's to
// make: its own version table already tells it when there is nothing to do.
func managerNeed(database, owner string) (cnpg.Need, error) {
	store, err := library.Script(nil)
	if err != nil {
		return cnpg.Need{}, err
	}
	return cnpg.Need{
		Database: database,
		Owner:    owner,
		Schemas:  []string{library.PostgresSchema, tables.PostgresSchema},
		Init: []cnpg.Script{
			{Key: "library.sql", SQL: store},
			{Key: "livetv.sql", SQL: tables.Script()},
		},
	}, nil
}

// postgresDeclaration is the file's declaration with the manager's needs
// added, refused here when it could not be declared on a first install.
func postgresDeclaration(o postgresOptions) (cnpg.Declaration, error) {
	if o.File == "" {
		return cnpg.Declaration{}, errors.New("manager postgres: --file is required")
	}
	if o.Namespace == "" {
		return cnpg.Declaration{}, errors.New("manager postgres: --namespace is required")
	}
	d, err := cnpg.Load(o.File)
	if err != nil {
		return cnpg.Declaration{}, fmt.Errorf("manager postgres: %w", err)
	}
	if o.Database != "" {
		need, err := managerNeed(o.Database, o.Owner)
		if err != nil {
			return cnpg.Declaration{}, fmt.Errorf("manager postgres: %w", err)
		}
		d = d.With(need)
	}
	if _, err := d.Settle(cnpg.Live{}); err != nil {
		return cnpg.Declaration{}, fmt.Errorf("manager postgres: %w", err)
	}
	return d, nil
}

// postgresConnect reaches the Cluster's server by the address in a Secret.
// The Secret is read when a connection is first wanted and not before: a
// Cluster this run makes is not asked, and has no Secret until the operator
// has written one.
func postgresConnect(core kubernetes.Interface, namespace, secret, key string) cnpg.Connect {
	return func(ctx context.Context, database string) (*pgx.Conn, error) {
		got, err := core.CoreV1().Secrets(namespace).Get(ctx, secret, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("the address in Secret %s: %w", secret, err)
		}
		dsn := string(got.Data[key])
		if dsn == "" {
			return nil, fmt.Errorf("the address in Secret %s: it has no key %s", secret, key)
		}
		cfg, err := postgres.Config(dsn, "manager-postgres")
		if err != nil {
			return nil, err
		}
		return cnpg.Connector(cfg)(ctx, database)
	}
}

func runPostgresDeclare(ctx context.Context, lo logging.Options, to tracing.Options, o postgresOptions) error {
	// The pod's own logging flags and format: these lines are read beside
	// the manager's.
	d, err := postgresDeclaration(o)
	if err != nil {
		return err
	}
	to.ServiceName = "manager"
	ctx, shutdown, err := obs.Bootstrap(ctx, lo, to)
	if err != nil {
		return err
	}
	defer shutdown()
	ctx = logging.Subsystem(ctx, "manager.postgres")
	cfg := o.RESTConfig
	if cfg == nil {
		if cfg, err = ctrl.GetConfig(); err != nil {
			return fmt.Errorf("manager postgres: kubeconfig: %w", err)
		}
	}
	objects, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return fmt.Errorf("manager postgres: %w", err)
	}
	core, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return fmt.Errorf("manager postgres: %w", err)
	}
	if o.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, o.Timeout)
		defer cancel()
	}
	c := cnpg.Client{
		Objects:   objects,
		Secrets:   core.CoreV1(),
		Namespace: o.Namespace,
		Manager:   string(k8s.ManagerPostgres),
		Adopter:   string(k8s.ManagerPostgresAdopted),
		Log:       logging.FromContext(ctx),
		Every:     o.Every,
	}
	if o.AddressSecret != "" {
		c.Postgres = postgresConnect(core, o.Namespace, o.AddressSecret, o.AddressKey)
		c.Address = cnpg.SecretKey{Name: o.AddressSecret, Key: o.AddressKey}
	}
	settled, err := c.Declare(ctx, d)
	if err != nil {
		return fmt.Errorf("manager postgres: %w", err)
	}
	if err := c.Wait(ctx, settled); err != nil {
		return fmt.Errorf("manager postgres: %w", err)
	}
	logging.FromContext(ctx).InfoContext(ctx, "the declaration is made", "cluster", settled.Cluster.Metadata.Name,
		"roles", len(settled.Roles), "databases", len(settled.Databases), "adopted", len(settled.Adopted))
	return nil
}

func runPostgresRender(out io.Writer, o postgresOptions) error {
	d, err := postgresDeclaration(o)
	if err != nil {
		return err
	}
	// Over nothing: what a first install is given.
	first, err := d.Settle(cnpg.Live{})
	if err != nil {
		return fmt.Errorf("manager postgres: %w", err)
	}
	for _, obj := range first.Objects(o.Namespace) {
		raw, err := yaml.Marshal(obj.Object)
		if err != nil {
			return fmt.Errorf("manager postgres: %w", err)
		}
		if _, err := fmt.Fprintf(out, "---\n%s", raw); err != nil {
			return err
		}
	}
	return nil
}
