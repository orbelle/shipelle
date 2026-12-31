package pgadmin

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	SchemaAdmin = "schema_admin"
	Writer      = "writer"
	Reader      = "reader"
	Port        = 5432
	Maintenance = "postgres"
	Person      = "user"
	Service     = "service"

	connectTimeout = 10 * time.Second
	dependentsLeft = "2BP01"
	principals     = "pg_catalog.pgaadauth_list_principals(false) AS p(name, kind, oid, tenant, mfa, admin)"
)

var Roles = []string{SchemaAdmin, Writer, Reader}

var databaseName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,38}[a-z0-9]$`)

var (
	ErrDatabaseName = errors.New("database name must be lowercase letters, digits and underscores, starting with a letter, 2-40 long, and not postgres, template0, template1 or azure_*")
	ErrRole         = errors.New("role must be schema_admin, writer or reader")
	ErrNoDatabase   = errors.New("database not found")
	ErrRoleStays    = errors.New("shipelle does not remove the Postgres role")
	ErrNotMade      = errors.New("shipelle did not create the database, so it does not delete it")
)

func CheckDatabase(db string) error {
	if !databaseName.MatchString(db) || db == Maintenance || strings.HasPrefix(db, "template") || strings.HasPrefix(db, "azure") || strings.Contains(db, "__") {
		return ErrDatabaseName
	}
	return nil
}

func CheckRole(role string) error {
	for _, r := range Roles {
		if r == role {
			return nil
		}
	}
	return ErrRole
}

func Group(db, role string) string {
	return db + "_" + role
}

type Principal struct {
	Name     string
	ObjectID string
	Type     string
}

type Member struct {
	Name string `json:"name"`
	Role string `json:"role"`
}

type Connection struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type Use struct {
	Members     []Member
	Connections []Connection
}

type Admin struct {
	Connect func(ctx context.Context, database string) (*pgx.Conn, error)
}

func Entra(host, user string, token func(context.Context) (string, error)) Admin {
	return Admin{Connect: func(ctx context.Context, database string) (*pgx.Conn, error) {
		password, err := token(ctx)
		if err != nil {
			return nil, fmt.Errorf("postgres token: %w", err)
		}
		cfg, err := pgx.ParseConfig("")
		if err != nil {
			return nil, err
		}
		cfg.Host, cfg.Port, cfg.Database, cfg.User, cfg.Password = host, Port, database, user, password
		cfg.TLSConfig = &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
		cfg.Fallbacks = nil
		cfg.ConnectTimeout = connectTimeout
		return pgx.ConnectConfig(ctx, cfg)
	}}
}

func ident(name string) string {
	return pgx.Identifier{name}.Sanitize()
}

func idents(names ...string) string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = ident(n)
	}
	return strings.Join(out, ", ")
}

func exists(ctx context.Context, c *pgx.Conn, query, name string) (bool, error) {
	var ok bool
	err := c.QueryRow(ctx, query, name).Scan(&ok)
	return ok, err
}

func databaseExists(ctx context.Context, c *pgx.Conn, db string) (bool, error) {
	return exists(ctx, c, "SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)", db)
}

func roleExists(ctx context.Context, c *pgx.Conn, role string) (bool, error) {
	return exists(ctx, c, "SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)", role)
}

func run(ctx context.Context, c *pgx.Conn, stmts ...string) error {
	for _, s := range stmts {
		if _, err := c.Exec(ctx, s); err != nil {
			return fmt.Errorf("%s: %w", strings.SplitN(s, " ", 3)[0]+" "+strings.SplitN(s, " ", 3)[1], err)
		}
	}
	return nil
}

func (a Admin) Create(ctx context.Context, db string) (bool, error) {
	if err := CheckDatabase(db); err != nil {
		return false, err
	}
	c, err := a.Connect(ctx, Maintenance)
	if err != nil {
		return false, err
	}
	defer c.Close(context.Background())
	found, err := databaseExists(ctx, c, db)
	if err != nil {
		return false, err
	}
	if !found {
		if err := run(ctx, c, "CREATE DATABASE "+ident(db)); err != nil {
			return false, err
		}
	}
	for _, r := range Roles {
		g := Group(db, r)
		ok, err := roleExists(ctx, c, g)
		if err != nil {
			return false, err
		}
		if !ok {
			if err := run(ctx, c, "CREATE ROLE "+ident(g)+" NOLOGIN"); err != nil {
				return false, err
			}
		}
	}
	admin, writer, reader := Group(db, SchemaAdmin), Group(db, Writer), Group(db, Reader)
	if err := run(ctx, c, "GRANT "+ident(admin)+" TO CURRENT_USER WITH INHERIT FALSE, SET TRUE"); err != nil {
		return false, err
	}
	d, err := a.Connect(ctx, db)
	if err != nil {
		return false, err
	}
	defer d.Close(context.Background())
	err = run(ctx, d,
		"REVOKE ALL ON DATABASE "+ident(db)+" FROM PUBLIC",
		"GRANT CONNECT, TEMPORARY ON DATABASE "+ident(db)+" TO "+idents(admin, writer, reader),
		"GRANT CREATE ON DATABASE "+ident(db)+" TO "+ident(admin),
		"REVOKE ALL ON SCHEMA public FROM PUBLIC",
		"GRANT USAGE, CREATE ON SCHEMA public TO "+ident(admin),
		"GRANT USAGE ON SCHEMA public TO "+idents(writer, reader),
		"GRANT ALL ON ALL TABLES IN SCHEMA public TO "+ident(admin),
		"GRANT ALL ON ALL SEQUENCES IN SCHEMA public TO "+ident(admin),
		"GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO "+ident(writer),
		"GRANT USAGE, SELECT, UPDATE ON ALL SEQUENCES IN SCHEMA public TO "+ident(writer),
		"GRANT SELECT ON ALL TABLES IN SCHEMA public TO "+ident(reader),
		"GRANT SELECT ON ALL SEQUENCES IN SCHEMA public TO "+ident(reader),
		"SET ROLE "+ident(admin),
		"ALTER DEFAULT PRIVILEGES GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO "+ident(writer),
		"ALTER DEFAULT PRIVILEGES GRANT USAGE, SELECT, UPDATE ON SEQUENCES TO "+ident(writer),
		"ALTER DEFAULT PRIVILEGES GRANT SELECT ON TABLES TO "+ident(reader),
		"ALTER DEFAULT PRIVILEGES GRANT SELECT ON SEQUENCES TO "+ident(reader),
		"ALTER DEFAULT PRIVILEGES GRANT USAGE ON SCHEMAS TO "+idents(writer, reader),
		"RESET ROLE",
	)
	return !found, err
}

func (a Admin) ready(ctx context.Context, c *pgx.Conn, db string) error {
	ok, err := databaseExists(ctx, c, db)
	if err != nil {
		return err
	}
	for _, r := range Roles {
		if !ok {
			break
		}
		if ok, err = roleExists(ctx, c, Group(db, r)); err != nil {
			return err
		}
	}
	if !ok {
		return fmt.Errorf("%w: %s", ErrNoDatabase, db)
	}
	return nil
}

func (a Admin) Grant(ctx context.Context, db string, p Principal, role string) error {
	if err := CheckDatabase(db); err != nil {
		return err
	}
	if err := CheckRole(role); err != nil {
		return err
	}
	if p.Name == "" || (p.Type != Person && p.Type != Service) {
		return errors.New("principal needs a name and a type, user or service")
	}
	c, err := a.Connect(ctx, Maintenance)
	if err != nil {
		return err
	}
	defer c.Close(context.Background())
	if err := a.ready(ctx, c, db); err != nil {
		return err
	}
	ok, err := roleExists(ctx, c, p.Name)
	if err != nil {
		return err
	}
	if ok && p.Type == Service && p.ObjectID != "" {
		old, err := ownerOf(ctx, c, p.Name)
		if err != nil {
			return err
		}
		if !strings.EqualFold(old.oid, p.ObjectID) {
			if err := replaceable(ctx, c, p.Name, old); err != nil {
				return err
			}
			if err := dropRole(ctx, c, p.Name); err != nil {
				return err
			}
			ok = false
		}
	}
	switch {
	case ok:
	case p.ObjectID == "":
		return errors.New(p.Name + " has no Postgres role yet and no object id to create it with")
	default:
		if _, err := c.Exec(ctx, "SELECT * FROM pgaadauth_create_principal_with_oid($1, $2, $3, false, false)", p.Name, p.ObjectID, p.Type); err != nil {
			return fmt.Errorf("pgaadauth_create_principal_with_oid %s: %w", p.Name, err)
		}
	}
	stmts := []string{"GRANT " + ident(Group(db, role)) + " TO " + ident(p.Name)}
	for _, r := range Roles {
		if r != role {
			stmts = append(stmts, "REVOKE "+ident(Group(db, r))+" FROM "+ident(p.Name))
		}
	}
	return run(ctx, c, stmts...)
}

type owner struct {
	kind, oid string
	admin     bool
}

func ownerOf(ctx context.Context, c *pgx.Conn, role string) (owner, error) {
	var o owner
	err := c.QueryRow(ctx, "SELECT p.kind, p.oid, p.admin::int = 1 FROM "+principals+" WHERE p.name = $1", role).Scan(&o.kind, &o.oid, &o.admin)
	if errors.Is(err, pgx.ErrNoRows) {
		return owner{}, nil
	}
	return o, err
}

func (a Admin) Owner(ctx context.Context, role string) (string, error) {
	c, err := a.Connect(ctx, Maintenance)
	if err != nil {
		return "", err
	}
	defer c.Close(context.Background())
	o, err := ownerOf(ctx, c, role)
	return o.oid, err
}

func groupsOf(ctx context.Context, c *pgx.Conn, role string) ([]string, error) {
	rows, err := c.Query(ctx, `SELECT DISTINCT g.rolname::text FROM pg_auth_members a
		JOIN pg_roles g ON g.oid = a.roleid
		JOIN pg_roles m ON m.oid = a.member
		WHERE m.rolname = $1 ORDER BY 1`, role)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func isGroup(name string) bool {
	for _, r := range Roles {
		if db, ok := strings.CutSuffix(name, "_"+r); ok && CheckDatabase(db) == nil {
			return true
		}
	}
	return false
}

func replaceable(ctx context.Context, c *pgx.Conn, role string, o owner) error {
	why := ""
	switch {
	case o.kind != Service:
		why = "it is not the role of an app"
	case o.admin:
		why = "it is an administrator of the server"
	default:
		groups, err := groupsOf(ctx, c, role)
		if err != nil {
			return err
		}
		for _, g := range groups {
			if !isGroup(g) {
				why = "it is a member of " + g + ", which shipelle did not give it"
			}
		}
	}
	if why == "" {
		return nil
	}
	return fmt.Errorf("%w %s, which belongs to another identity than the app: %s. When nobody needs it, an Entra administrator of the server runs DROP ROLE %s; in the database postgres", ErrRoleStays, role, why, ident(role))
}

func dropRole(ctx context.Context, c *pgx.Conn, role string) error {
	groups, err := groupsOf(ctx, c, role)
	if err != nil {
		return err
	}
	for _, g := range groups {
		if !isGroup(g) {
			continue
		}
		if err := run(ctx, c, "REVOKE "+ident(g)+" FROM "+ident(role)); err != nil {
			return err
		}
	}
	err = run(ctx, c, "DROP ROLE "+ident(role))
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == dependentsLeft {
		return fmt.Errorf("%w %s, because objects depend on it (%s), and it removes no data. An Entra administrator of the server gives them to another role with REASSIGN OWNED BY %s TO <role>; in each database named, takes the rights that are left with REVOKE, and then runs DROP ROLE %s; in the database postgres", ErrRoleStays, role, strings.ReplaceAll(pe.Detail, "\n", ", "), ident(role), ident(role))
	}
	if err != nil {
		return fmt.Errorf("%w %s, because Postgres refused it (%w). An Entra administrator of the server runs DROP ROLE %s; in the database postgres", ErrRoleStays, role, err, ident(role))
	}
	return nil
}

func (a Admin) Drop(ctx context.Context, role, objectID string) (bool, error) {
	c, err := a.Connect(ctx, Maintenance)
	if err != nil {
		return false, err
	}
	defer c.Close(context.Background())
	o, err := ownerOf(ctx, c, role)
	if err != nil || o.oid == "" || !strings.EqualFold(o.oid, objectID) {
		return false, err
	}
	if o.admin {
		return false, fmt.Errorf("%w %s, because it is an administrator of the server", ErrRoleStays, role)
	}
	if err := dropRole(ctx, c, role); err != nil {
		return false, err
	}
	return true, nil
}

func (a Admin) Revoke(ctx context.Context, db, principal string) (bool, error) {
	if err := CheckDatabase(db); err != nil {
		return false, err
	}
	c, err := a.Connect(ctx, Maintenance)
	if err != nil {
		return false, err
	}
	defer c.Close(context.Background())
	if err := a.ready(ctx, c, db); err != nil {
		return false, err
	}
	ok, err := roleExists(ctx, c, principal)
	if err != nil || !ok {
		return false, err
	}
	members, err := a.members(ctx, c, db)
	if err != nil {
		return false, err
	}
	held := false
	for _, m := range members {
		held = held || m.Name == principal
	}
	var stmts []string
	for _, r := range Roles {
		stmts = append(stmts, "REVOKE "+ident(Group(db, r))+" FROM "+ident(principal))
	}
	return held, run(ctx, c, stmts...)
}

func (a Admin) Members(ctx context.Context, db string) ([]Member, error) {
	if err := CheckDatabase(db); err != nil {
		return nil, err
	}
	c, err := a.Connect(ctx, Maintenance)
	if err != nil {
		return nil, err
	}
	defer c.Close(context.Background())
	if err := a.ready(ctx, c, db); err != nil {
		return nil, err
	}
	return a.members(ctx, c, db)
}

func (a Admin) members(ctx context.Context, c *pgx.Conn, db string) ([]Member, error) {
	groups := map[string]string{}
	names := []string{}
	for _, r := range Roles {
		groups[Group(db, r)] = r
		names = append(names, Group(db, r))
	}
	rows, err := c.Query(ctx, `SELECT m.rolname, g.rolname FROM pg_auth_members a
		JOIN pg_roles g ON g.oid = a.roleid
		JOIN pg_roles m ON m.oid = a.member
		WHERE g.rolname = ANY($1) AND m.rolname <> CURRENT_USER AND m.rolcanlogin`, names)
	if err != nil {
		return nil, err
	}
	out := []Member{}
	for rows.Next() {
		var m, g string
		if err := rows.Scan(&m, &g); err != nil {
			return nil, err
		}
		out = append(out, Member{Name: m, Role: groups[g]})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func madeHere(ctx context.Context, c *pgx.Conn, db string) error {
	var holder string
	var own bool
	err := c.QueryRow(ctx, "SELECT pg_get_userbyid(datdba)::text, pg_get_userbyid(datdba) = CURRENT_USER FROM pg_database WHERE datname = $1", db).Scan(&holder, &own)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return fmt.Errorf("%w: %s", ErrNoDatabase, db)
	case err != nil:
		return err
	case !own:
		return fmt.Errorf("%w: %s belongs to %s in Postgres, and one that shipelle created belongs to the shipelle server", ErrNotMade, db, holder)
	}
	for _, r := range Roles {
		ok, err := roleExists(ctx, c, Group(db, r))
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%w: %s has no Postgres role %s, which shipelle db create makes. If that command stopped half way, run it again first", ErrNotMade, db, Group(db, r))
		}
	}
	return nil
}

func (a Admin) use(ctx context.Context, c *pgx.Conn, db string) (Use, error) {
	if err := madeHere(ctx, c, db); err != nil {
		return Use{}, err
	}
	members, err := a.members(ctx, c, db)
	if err != nil {
		return Use{}, err
	}
	rows, err := c.Query(ctx, "SELECT usename::text, count(*)::int FROM pg_stat_activity WHERE datname = $1 AND usename IS NOT NULL GROUP BY 1 ORDER BY 1", db)
	if err != nil {
		return Use{}, err
	}
	open, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Connection])
	return Use{Members: members, Connections: open}, err
}

func (a Admin) Use(ctx context.Context, db string) (Use, error) {
	if err := CheckDatabase(db); err != nil {
		return Use{}, err
	}
	c, err := a.Connect(ctx, Maintenance)
	if err != nil {
		return Use{}, err
	}
	defer c.Close(context.Background())
	return a.use(ctx, c, db)
}

func (a Admin) Delete(ctx context.Context, db string, allow func(Use) error) (Use, string, error) {
	if err := CheckDatabase(db); err != nil {
		return Use{}, "", err
	}
	c, err := a.Connect(ctx, Maintenance)
	if err != nil {
		return Use{}, "", err
	}
	defer c.Close(context.Background())
	u, err := a.use(ctx, c, db)
	if err != nil {
		return Use{}, "", err
	}
	if err := allow(u); err != nil {
		return u, "", err
	}
	if err := run(ctx, c, "DROP DATABASE "+ident(db)+" WITH (FORCE)"); err != nil {
		return u, "", err
	}
	var left []string
	for _, r := range Roles {
		g := Group(db, r)
		err := run(ctx, c, "DROP ROLE "+ident(g))
		if err == nil {
			continue
		}
		left = append(left, g+" ("+err.Error()+")")
		for _, m := range u.Members {
			if m.Role != r {
				continue
			}
			if err := run(ctx, c, "REVOKE "+ident(g)+" FROM "+ident(m.Name)); err != nil {
				left = append(left, m.Name+" in "+g+" ("+err.Error()+")")
			}
		}
	}
	return u, strings.Join(left, ", "), nil
}
