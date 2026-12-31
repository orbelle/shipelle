package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/appconfig"
	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/databases"
	"github.com/orbelle/shipelle/internal/pgadmin"
)

const (
	jobsPath          = "/providers/Microsoft.App/jobs"
	appTag            = "App"
	scheduleTag       = "Schedule"
	databaseUserTag   = "DatabaseUser"
	scheduleContainer = "schedule"
	maxJobName        = 32
	runSeconds        = 3600
)

type scheduledJob struct {
	Name     string            `json:"name"`
	Tags     map[string]string `json:"tags"`
	Identity struct {
		PrincipalID string `json:"principalId"`
	} `json:"identity"`
	Properties struct {
		Configuration map[string]any `json:"configuration"`
		Template      struct {
			Containers []map[string]any `json:"containers"`
		} `json:"template"`
	} `json:"properties"`
}

func (j scheduledJob) isOf(app string) bool {
	return j.Tags["ManagedBy"] == DeployedBy && j.Tags[appTag] == app && j.Tags[scheduleTag] != ""
}

func (j scheduledJob) user() string { return j.Tags[databaseUserTag] }

func scheduleJobName(app, schedule string) string {
	n := app + "-" + schedule
	if len(n) <= maxJobName {
		return n
	}
	sum := sha256.Sum256([]byte(app + "/" + schedule))
	return "s-" + hex.EncodeToString(sum[:])[:24]
}

func scheduleUserPrefix(app string) string { return app + "." }

func scheduleUser(app, schedule string) string {
	return scheduleUserPrefix(app) + schedule + "." + revisionSuffix(time.Now())
}

func (s *Server) listJobs(ctx context.Context) ([]scheduledJob, error) {
	var out []scheduledJob
	err := s.ARM.List(ctx, jobsPath, appsAPI, func(raw json.RawMessage) error {
		var j scheduledJob
		if err := json.Unmarshal(raw, &j); err != nil {
			return err
		}
		out = append(out, j)
		return nil
	})
	if errors.Is(err, arm.ErrNotFound) {
		return nil, nil
	}
	return out, err
}

func jobsOf(app string, all []scheduledJob) []scheduledJob {
	return slices.DeleteFunc(slices.Clone(all), func(j scheduledJob) bool { return !j.isOf(app) })
}

func (s *Server) appJobs(ctx context.Context, app string) ([]scheduledJob, error) {
	all, err := s.listJobs(ctx)
	return jobsOf(app, all), err
}

func foreignJob(app string, want []appconfig.Schedule, all []scheduledJob) string {
	for _, sc := range want {
		name := scheduleJobName(app, sc.Name)
		for _, j := range all {
			if j.Name == name && (!j.isOf(app) || j.Tags[scheduleTag] != sc.Name) {
				return "schedules: " + sc.Name + " needs the Azure job name " + name + ", and a job that shipelle did not make for it has that name: give the schedule another name"
			}
		}
	}
	return ""
}

func scheduleTemplate(app map[string]any, volumes []map[string]any, command []any, tags map[string]string, user string) map[string]any {
	c := releaseInit(app, command)
	c["name"] = scheduleContainer
	own := attachedVars(tags, user)
	old, _ := c["env"].([]any)
	env := []any{}
	for _, e := range old {
		name, ref := envEntry(e)
		for _, v := range own {
			if n, _ := envEntry(v); !ref && n == name {
				e = v
			}
		}
		env = append(env, e)
	}
	c["env"] = env
	t := map[string]any{"containers": []any{c}}
	if volumes != nil {
		t["volumes"] = volumes
	}
	return t
}

func (s *Server) changeJob(ctx context.Context, method, verb string, name string, body, out any) error {
	o, err := s.ARM.Update(ctx, method, jobsPath+"/"+name, appsAPI, body, out, s.waiting().opEvery, s.waiting().opTries)
	if err != nil {
		return err
	}
	if o.Failed() {
		return &opFailure{verb: verb, app: "job " + name, o: o}
	}
	if method == http.MethodDelete && !o.Succeeded() {
		return errors.New("Azure has not finished removing job " + name)
	}
	return nil
}

func (s *Server) removeJob(ctx context.Context, name string) error {
	err := s.changeJob(ctx, http.MethodDelete, "remove", name, nil, nil)
	if errors.Is(err, arm.ErrNotFound) {
		return nil
	}
	return err
}

func (s *Server) takeScheduleRoles(ctx context.Context, admin DBAdmin, members []pgadmin.Member, app, db, role string, jobs []scheduledJob) error {
	for _, m := range members {
		if !strings.HasPrefix(m.Name, scheduleUserPrefix(app)) || kindOf(m.Name) != "schedule" {
			continue
		}
		current := slices.ContainsFunc(jobs, func(j scheduledJob) bool { return j.user() == m.Name })
		if current && m.Role == role {
			continue
		}
		if _, err := admin.Revoke(ctx, db, m.Name); err != nil {
			return fmt.Errorf("taking the role on database %s from the schedules of %s: %w", db, app, err)
		}
	}
	return nil
}

func (s *Server) giveScheduleRoles(ctx context.Context, admin DBAdmin, app, db, role string, jobs []scheduledJob) error {
	if role == "" {
		return nil
	}
	for _, j := range jobs {
		if j.Identity.PrincipalID == "" || j.user() == "" {
			return fmt.Errorf("schedule %s of %s has no identity yet, so it has no role on database %s: run shipelle deploy again", j.Tags[scheduleTag], app, db)
		}
		if err := admin.Grant(ctx, db, pgadmin.Principal{Name: j.user(), ObjectID: j.Identity.PrincipalID, Type: pgadmin.Service}, role); err != nil {
			return fmt.Errorf("giving schedule %s of %s its role on database %s: %w", j.Tags[scheduleTag], app, db, err)
		}
	}
	return nil
}

func (s *Server) grantWithSchedules(ctx context.Context, admin DBAdmin, db string, p pgadmin.Principal, role string) error {
	jobs, err := s.appJobs(ctx, p.Name)
	if err != nil {
		return err
	}
	members, err := admin.Members(ctx, db)
	if err != nil {
		return err
	}
	if err := s.takeScheduleRoles(ctx, admin, members, p.Name, db, role, jobs); err != nil {
		return err
	}
	if err := admin.Grant(ctx, db, p, role); err != nil {
		return err
	}
	return s.giveScheduleRoles(ctx, admin, p.Name, db, role, jobs)
}

func (s *Server) revokeWithSchedules(ctx context.Context, admin DBAdmin, db, app string) (bool, error) {
	members, err := admin.Members(ctx, db)
	if err != nil {
		return false, err
	}
	if err := s.takeScheduleRoles(ctx, admin, members, app, db, "", nil); err != nil {
		return false, err
	}
	return admin.Revoke(ctx, db, app)
}

func noPostgres(err error) bool {
	var off *pgUnavailable
	var se *arm.StatusError
	return errors.As(err, &off) || errors.As(err, &se) && se.Code == "MissingSubscriptionRegistration"
}

func (s *Server) matchScheduleRoles(ctx context.Context, app, principal string, tags map[string]string, jobs []scheduledJob) error {
	srv, admin, err := s.postgres(ctx)
	if noPostgres(err) && tags[databaseTag] == "" {
		return nil
	}
	if err != nil {
		return err
	}
	_, all, err := databases.List(ctx, s.ARM)
	if err != nil {
		return err
	}
	own, err := ownsRole(ctx, admin, app, principal)
	if err != nil {
		return err
	}
	for _, d := range all {
		if d.Server != srv.name || pgadmin.CheckDatabase(d.Name) != nil {
			continue
		}
		members, err := admin.Members(ctx, d.Name)
		if errors.Is(err, pgadmin.ErrNoDatabase) {
			continue
		}
		if err != nil {
			return err
		}
		role := ""
		if own {
			role = memberRole(members, app)
		}
		if err := s.takeScheduleRoles(ctx, admin, members, app, d.Name, role, jobs); err != nil {
			return err
		}
		if err := s.giveScheduleRoles(ctx, admin, app, d.Name, role, jobs); err != nil {
			return err
		}
	}
	return nil
}

type scheduleSpec struct {
	app       string
	principal string
	location  string
	envID     string
	profile   string
	tags      map[string]string
	container map[string]any
	volumes   []map[string]any
	secrets   []map[string]string
	registry  any
	identity  map[string]any

	identitySettings []identitySetting
}

func (s *Server) putSchedule(ctx context.Context, spec scheduleSpec, sc appconfig.Schedule, have []scheduledJob) (scheduledJob, error) {
	job := scheduledJob{Name: scheduleJobName(spec.app, sc.Name)}
	for _, j := range have {
		if j.Name == job.Name {
			job = j
		}
	}
	existing := job
	user := job.user()
	if user == "" {
		user = scheduleUser(spec.app, sc.Name)
	}
	job.Tags = map[string]string{"Environment": s.Env, appTag: spec.app, "ManagedBy": DeployedBy, scheduleTag: sc.Name, databaseUserTag: user}
	command := make([]any, len(sc.Command))
	for i, a := range sc.Command {
		command[i] = a
	}
	props := map[string]any{
		"environmentId": spec.envID,
		"configuration": map[string]any{
			"triggerType":           "Schedule",
			"replicaTimeout":        runSeconds,
			"replicaRetryLimit":     0,
			"scheduleTriggerConfig": map[string]any{"cronExpression": sc.Schedule, "parallelism": 1, "replicaCompletionCount": 1},
			"registries":            []any{spec.registry},
			"secrets":               spec.secrets,
		},
		"template": scheduleTemplate(spec.container, spec.volumes, command, spec.tags, user),
	}
	if len(spec.identitySettings) > 0 {
		props["configuration"].(map[string]any)["identitySettings"] = spec.identitySettings
	} else if kept := existing.Properties.Configuration["identitySettings"]; kept != nil {
		props["configuration"].(map[string]any)["identitySettings"] = kept
	}
	if spec.profile != "" {
		props["workloadProfileName"] = spec.profile
	}
	body := map[string]any{"location": spec.location, "tags": job.Tags, "identity": spec.identity, "properties": props}
	if err := s.changeJob(ctx, http.MethodPut, "set up", job.Name, body, nil); err != nil {
		return existing, fmt.Errorf("schedule %s is not set up: %w", sc.Name, err)
	}
	var written scheduledJob
	if err := s.ARM.Get(ctx, jobsPath+"/"+job.Name, appsAPI, &written); err != nil {
		return job, fmt.Errorf("schedule %s cannot be read: %w", sc.Name, err)
	}
	if written.Identity.PrincipalID != "" {
		job.Identity = written.Identity
	}
	return job, nil
}

func (s *Server) applySchedules(ctx context.Context, spec scheduleSpec, want []appconfig.Schedule, have []scheduledJob) error {
	if len(want) == 0 && len(have) == 0 {
		return nil
	}
	var problems []string
	current := []scheduledJob{}
	for _, sc := range want {
		job, err := s.putSchedule(ctx, spec, sc, have)
		if err != nil {
			problems = append(problems, err.Error())
		}
		if len(job.Tags) > 0 {
			current = append(current, job)
		}
	}
	gone := slices.DeleteFunc(slices.Clone(have), func(j scheduledJob) bool {
		return slices.ContainsFunc(want, func(sc appconfig.Schedule) bool { return sc.Name == j.Tags[scheduleTag] })
	})
	if err := s.matchScheduleRoles(ctx, spec.app, spec.principal, spec.tags, current); err != nil {
		problems = append(problems, "the database roles of its schedules are not in line with the app's: "+err.Error())
	} else if _, err := s.removeJobs(ctx, gone); err != nil {
		problems = append(problems, err.Error())
	}
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	return nil
}

func (s *Server) removeJobs(ctx context.Context, gone []scheduledJob) ([]string, error) {
	removed := []string{}
	var problems []string
	for _, j := range gone {
		if err := s.removeJob(ctx, j.Name); err != nil {
			problems = append(problems, "schedule "+j.Tags[scheduleTag]+" is not removed: "+err.Error())
			continue
		}
		removed = append(removed, j.Tags[scheduleTag])
	}
	if len(problems) > 0 {
		return removed, errors.New(strings.Join(problems, "; "))
	}
	return removed, nil
}

func (s *Server) dropDatabaseRoles(ctx context.Context, app, principal string, tags map[string]string, scheduled bool) (bool, error) {
	if scheduled {
		if err := s.matchScheduleRoles(ctx, app, "", tags, nil); err != nil {
			return false, err
		}
	}
	if principal == "" {
		return false, nil
	}
	_, admin, err := s.postgres(ctx)
	if noPostgres(err) && tags[databaseTag] == "" {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return admin.Drop(ctx, app, principal)
}

func (s *Server) followApp(ctx context.Context, app string, tags map[string]string, containers, volumes []map[string]any, secrets []map[string]string) error {
	jobs, err := s.appJobs(ctx, app)
	var problems []string
	if err != nil {
		problems = append(problems, err.Error())
	}
	for _, j := range jobs {
		if len(containers) == 0 || len(j.Properties.Template.Containers) == 0 {
			problems = append(problems, "schedule "+j.Tags[scheduleTag]+" has no container")
			continue
		}
		command, _ := j.Properties.Template.Containers[0]["command"].([]any)
		props := map[string]any{"template": scheduleTemplate(containers[0], volumes, command, tags, j.user())}
		if secrets != nil {
			config := j.Properties.Configuration
			if config == nil {
				config = map[string]any{}
			}
			config["secrets"] = secrets
			props["configuration"] = config
		}
		if err := s.changeJob(ctx, http.MethodPatch, "change", j.Name, map[string]any{"properties": props}, nil); err != nil {
			problems = append(problems, "schedule "+j.Tags[scheduleTag]+": "+err.Error())
		}
	}
	if len(problems) > 0 {
		return errors.New("app " + app + " is changed, but its schedules are not: " + strings.Join(problems, "; ") + " (shipelle deploy brings them in line)")
	}
	return nil
}
