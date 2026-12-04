package tfgen

// GCP stack generation tests. The pure layer — file materialization, env
// resolution, domain-mapping gating, and the raw-only source restriction —
// runs against a temp working dir with no tofu and no gcloud involved.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gothicframework/core/config"
)

func gcpParams(workDir string) TfGenParams {
	return TfGenParams{
		Provider:    config.GCP,
		GcpProject:  "my-project-id",
		ProjectName: "app",
		Stage:       "dev",
		Suffix:      "abc123",
		Region:      "southamerica-east1",
		BucketName:  "app-dev-abc123",
		LambdaName:  "app-dev-abc123",
		StateBucket: "app-state-abc123",
		// The engine sets this on every GCP deploy: the build stamp the
		// layout and the page-wasm bootstrap append to /public/* URLs.
		AssetsVersion: "1733241600",
		EnvVars: map[string]config.EnvValue{
			"MY_VAR": config.EnvValue{Source: config.RawEnv, Value: "hello"},
		},
		InfraDir: filepath.Join(workDir, "no-infra"),
	}
}

func readJSONFile(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("unmarshal %s: %v", path, err)
	}
	return doc
}

// TestGcpPrepareGeneratesStack verifies the full GCP working-dir contract: the
// google provider + gcs backend, the GCP variables, the dynamic resources with
// the stage's ENV entries as container env, and the gothic_* output contract.
func TestGcpPrepareGeneratesStack(t *testing.T) {
	g := NewGenerator()
	workDir := t.TempDir()

	params := gcpParams(workDir)
	if err := g.Prepare(workDir, params); err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	// Provider/backend come from the embedded gcp main.tf.json — no aws
	// provider anywhere in the generated stack.
	main := readJSONFile(t, filepath.Join(workDir, "main.tf.json"))
	if _, ok := main["provider"].(map[string]any)["google"]; !ok {
		t.Fatalf("main.tf.json should declare a google provider, got: %v", main["provider"])
	}
	backend := main["terraform"].(map[string]any)["backend"].(map[string]any)["gcs"].(map[string]any)
	if backend["bucket"] != "${var.state_bucket}" {
		t.Errorf("gcs backend bucket = %v, want ${var.state_bucket}", backend["bucket"])
	}

	// resources.tf.json carries the stage's ENV as container env entries.
	res := readJSONFile(t, filepath.Join(workDir, "resources.tf.json"))
	crun := res["resource"].(map[string]any)["google_cloud_run_service"].(map[string]any)["main"].(map[string]any)
	containers := crun["template"].(map[string]any)["spec"].(map[string]any)["containers"].([]interface{})
	env := containers[0].(map[string]interface{})["env"].([]interface{})
	if len(env) != 3 {
		t.Fatalf("container env count = %d, want 3 (GOTHIC_PROVIDER + the build stamp + MY_VAR)", len(env))
	}
	gotStamp := false
	for _, e := range env {
		pair := e.(map[string]interface{})
		if pair["name"] == "GOTHIC_ASSETS_VERSION" {
			gotStamp = true
			if v, ok := pair["value"].(string); !ok || v == "" {
				t.Errorf("GOTHIC_ASSETS_VERSION env = %v, want the non-empty build stamp", pair["value"])
			}
		}
	}
	if !gotStamp {
		t.Error("container env missing GOTHIC_ASSETS_VERSION (every GCP deploy stamps its /public/* asset URLs)")
	}
	gotVar := false
	for _, e := range env {
		pair := e.(map[string]interface{})
		if pair["name"] == "MY_VAR" {
			gotVar = true
			if pair["value"] != `local.env_vars["MY_VAR"]` {
				t.Errorf("MY_VAR env value = %v, want the local.env_vars reference", pair["value"])
			}
		}
	}
	if !gotVar {
		t.Error("container env missing MY_VAR entry")
	}

	// env_resolved.tf.json resolves the raw env value into locals.
	envDoc := readJSONFile(t, filepath.Join(workDir, "env_resolved.tf.json"))
	locals := envDoc["locals"].(map[string]any)
	if got := locals["env_vars"].(map[string]any)["MY_VAR"]; got != "hello" {
		t.Errorf("locals.env_vars.MY_VAR = %v, want hello", got)
	}
	if _, ok := envDoc["data"]; ok {
		t.Error("GCP stack must not emit aws data-source blocks")
	}

	// gothic_outputs.tf.json is the user-infra locals contract. The basic
	// profile (the zero Serving) has no bucket, so the bucket local must be
	// absent along with its stack output file.
	contract := readJSONFile(t, filepath.Join(workDir, "gothic_outputs.tf.json"))
	gLocals := contract["locals"].(map[string]any)
	for _, name := range []string{"gothic_service_name", "gothic_service_url"} {
		if _, ok := gLocals[name]; !ok {
			t.Errorf("gothic_outputs.tf.json missing local %s", name)
		}
	}
	if _, ok := gLocals["gothic_bucket_name"]; ok {
		t.Error("basic profile must not reference a bucket in the locals contract")
	}
	if _, ok := res["resource"].(map[string]any)["google_storage_bucket"]; ok {
		t.Error("basic profile must not generate a GCS bucket resource")
	}
	for _, name := range []string{"gothic_bucket_outputs.tf.json"} {
		if _, err := os.Stat(filepath.Join(workDir, name)); !os.IsNotExist(err) {
			t.Errorf("%s must be absent on the basic profile", name)
		}
	}

	// No AWS-only files may leak into a GCP stack.
	for _, name := range []string{"gothic_cache_policy.tf.json"} {
		if _, err := os.Stat(filepath.Join(workDir, name)); err == nil {
			t.Errorf("%s must not be generated for GCP", name)
		}
	}
}

// TestGcpCDNProfileGeneratesBucket verifies the CDN profile materializes the
// private GCS bucket resource, its locals entry and its stack output file,
// which the basic profile must all omit.
func TestGcpCDNProfileGeneratesBucket(t *testing.T) {
	g := NewGenerator()
	workDir := t.TempDir()

	params := gcpParams(workDir)
	params.Serving = config.GCPCDNWithLoadBalancer
	if err := g.Prepare(workDir, params); err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	res := readJSONFile(t, filepath.Join(workDir, "resources.tf.json"))
	bucket, ok := res["resource"].(map[string]any)["google_storage_bucket"]
	if !ok {
		t.Fatal("CDN profile must generate the GCS bucket resource")
	}
	if got := bucket.(map[string]any)["main"].(map[string]any)["storage_class"]; got != "STANDARD" {
		t.Errorf("bucket storage_class = %v, want STANDARD", got)
	}
	contract := readJSONFile(t, filepath.Join(workDir, "gothic_outputs.tf.json"))
	if _, ok := contract["locals"].(map[string]any)["gothic_bucket_name"]; !ok {
		t.Error("CDN profile locals contract missing gothic_bucket_name")
	}
	out := readJSONFile(t, filepath.Join(workDir, "gothic_bucket_outputs.tf.json"))
	if _, ok := out["output"].(map[string]any)["gcs_bucket_name"]; !ok {
		t.Error("gothic_bucket_outputs.tf.json missing gcs_bucket_name output")
	}
}

// TestGcpCDNProfileGeneratesEdgeStack verifies the CDN profile's edge: the
// serverless NEG fronting the service, the CDN-enabled backend, the url map,
// the managed certificate for the stage domain, the HTTPS proxy, the reserved
// IP and the forwarding rule, plus the least-privilege app service account
// reading only its own bucket (the allUsers invoker is the WHO gate that lets
// the load balancer invoke; the ingress annotation is the WHERE gate). No
// Cloud Run domain mapping may appear.
func TestGcpCDNProfileGeneratesEdgeStack(t *testing.T) {
	g := NewGenerator()
	workDir := t.TempDir()

	params := gcpParams(workDir)
	params.Serving = config.GCPCDNWithLoadBalancer
	params.CustomDomain = &config.EnvValue{Source: config.RawEnv, Value: "app.example.com"}
	if err := g.Prepare(workDir, params); err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	doc := readJSONFile(t, filepath.Join(workDir, "resources.tf.json"))
	res := doc["resource"].(map[string]any)
	for _, kind := range []string{
		"google_compute_region_network_endpoint_group",
		"google_compute_backend_service",
		"google_compute_url_map",
		"google_compute_managed_ssl_certificate",
		"google_compute_target_https_proxy",
		"google_compute_global_address",
		"google_compute_global_forwarding_rule",
		"google_service_account",
		"google_storage_bucket_iam_member",
	} {
		if _, ok := res[kind]; !ok {
			t.Errorf("CDN profile stack missing resource %s", kind)
		}
	}

	// The backend carries the CDN on USE_ORIGIN_HEADERS: the app's
	// Cache-Control headers decide what the edge keeps.
	backend := res["google_compute_backend_service"].(map[string]any)["main"].(map[string]any)
	if backend["enable_cdn"] != true {
		t.Error("backend service must enable the CDN")
	}
	policy := backend["cdn_policy"].(map[string]any)
	if policy["cache_mode"] != "USE_ORIGIN_HEADERS" {
		t.Errorf("cdn_policy.cache_mode = %v, want USE_ORIGIN_HEADERS", policy["cache_mode"])
	}
	if got, ok := policy["signed_url_cache_max_age_sec"]; !ok || got != float64(0) {
		t.Errorf("cdn_policy.signed_url_cache_max_age_sec = %v, want the explicit 0 (the provider requires one of it or cache_key_policy)", got)
	}
	if backend["load_balancing_scheme"] != "EXTERNAL_MANAGED" {
		t.Errorf("backend load_balancing_scheme = %v, want EXTERNAL_MANAGED", backend["load_balancing_scheme"])
	}
	frule := res["google_compute_global_forwarding_rule"].(map[string]any)["main"].(map[string]any)
	if frule["load_balancing_scheme"] != "EXTERNAL_MANAGED" {
		t.Errorf("forwarding rule load_balancing_scheme = %v, want EXTERNAL_MANAGED", frule["load_balancing_scheme"])
	}
	// The certificate is issued for the stage's domain value. Its name is
	// keyed on that domain (so a domain change issues a new certificate) and
	// it is created before destroyed (the proxy references the old one until
	// its own update lands).
	cert := res["google_compute_managed_ssl_certificate"].(map[string]any)["main"].(map[string]any)
	if !strings.Contains(cert["name"].(string), "sha256(local.custom_domain)") {
		t.Errorf("managed cert name = %v, want the domain-keyed name", cert["name"])
	}
	if got := cert["lifecycle"].(map[string]any)["create_before_destroy"]; got != true {
		t.Errorf("managed cert create_before_destroy = %v, want true (the proxy keeps referencing the old cert until its update)", got)
	}
	domains := cert["managed"].(map[string]any)["domains"].([]interface{})
	if len(domains) != 1 || domains[0] != "${local.custom_domain}" {
		t.Errorf("managed cert domains = %v, want the local.custom_domain reference", domains)
	}
	// The app runs as its own least-privilege service account; the account_id
	// derivation must respect the GCP 30-char cap for long service names.
	spec := res["google_cloud_run_service"].(map[string]any)["main"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)
	if got := spec["service_account_name"]; got != "${google_service_account.app.email}" {
		t.Errorf("service_account_name = %v, want the app SA", got)
	}
	if got := gcpServiceAccountID("gothic-basic16-dev-a4bdfbda"); got != "gothic-basic16-deva4bdfbda-app" {
		t.Errorf("gcpServiceAccountID(long) = %q, want the head+tail derivation within 30 chars (len %d)", got, len(got))
	}
	if got := gcpServiceAccountID("short-svc"); got != "short-svc-app" {
		t.Errorf("gcpServiceAccountID(short) = %q, want the plain name plus -app", got)
	}
	// The service refuses public traffic on run.app: the ingress annotation
	// is the WHERE gate (Google's current LB + Cloud Run recommendation),
	// while the allUsers invoker is the WHO gate that lets the LB invoke.
	svcMeta := res["google_cloud_run_service"].(map[string]any)["main"].(map[string]any)["metadata"].(map[string]any)
	if got := svcMeta["annotations"].(map[string]any)["run.googleapis.com/ingress"]; got != "internal-and-cloud-load-balancing" {
		t.Errorf("service ingress = %v, want internal-and-cloud-load-balancing", got)
	}
	member := res["google_cloud_run_service_iam_member"].(map[string]any)["public"].(map[string]any)
	if got := member["member"]; got != "allUsers" {
		t.Errorf("CDN invoker member = %v, want allUsers (NEG requests carry no caller identity)", got)
	}
	if got := member["role"]; got != "roles/run.invoker" {
		t.Errorf("CDN invoker role = %v, want roles/run.invoker", got)
	}
	// No Cloud Run domain mapping exists on the CDN profile: the domain lives
	// on the certificate, and DNS points at the reserved IP.
	if _, ok := res["google_cloud_run_domain_mapping"]; ok {
		t.Error("CDN profile must not generate a Cloud Run domain mapping")
	}
	// The mapping-referencing outputs are likewise absent (they would point at
	// a never-generated resource and fail tofu's static validation).
	if _, err := os.Stat(filepath.Join(workDir, "gothic_domain_outputs.tf.json")); !os.IsNotExist(err) {
		t.Error("gothic_domain_outputs.tf.json must be absent on the CDN profile")
	}

	// The managed-zone data source is absent here (CDN profile + no DNSZone).
	data, hasData := doc["data"].(map[string]any)
	if hasData {
		if _, ok := data["google_dns_managed_zone"]; ok {
			t.Error("CDN profile without DNSZone must not consult the DNS zone")
		}
		if _, ok := data["google_project"]; ok {
			t.Error("the google_project data source has no consumer in the CDN stack")
		}
	}

	// The CDN outputs carry the reserved IP and the url map to invalidate.
	out := readJSONFile(t, filepath.Join(workDir, "gothic_cdn_outputs.tf.json"))
	outputs := out["output"].(map[string]any)
	for _, name := range []string{"lb_ip", "cdn_url_map_name", "ssl_certificate_name"} {
		if _, ok := outputs[name]; !ok {
			t.Errorf("gothic_cdn_outputs.tf.json missing output %s", name)
		}
	}
}

// TestGcpServerLimitsExplicitMinimum verifies the container limits are always
// written: the platform minimum when the config leaves them at zero, and the
// configured values when present.
func TestGcpServerLimitsExplicitMinimum(t *testing.T) {
	workDir := t.TempDir()
	params := gcpParams(workDir)
	if err := WriteGcpResources(workDir, params); err != nil {
		t.Fatalf("WriteGcpResources: %v", err)
	}
	res := readJSONFile(t, filepath.Join(workDir, "resources.tf.json"))
	spec := res["resource"].(map[string]any)["google_cloud_run_service"].(map[string]any)["main"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)
	if got := spec["timeout_seconds"].(float64); got != 60 {
		t.Errorf("timeout_seconds = %v, want the 60 s minimum", got)
	}
	limits := spec["containers"].([]interface{})[0].(map[string]any)["resources"].(map[string]any)["limits"].(map[string]any)
	if limits["memory"] != "512Mi" {
		t.Errorf("memory limit = %v, want 512Mi", limits["memory"])
	}
	if limits["cpu"] != "1" {
		t.Errorf("cpu limit = %v, want 1", limits["cpu"])
	}

	// Explicit values flow through unchanged.
	workDir2 := t.TempDir()
	params2 := gcpParams(workDir2)
	params2.GcpServerMemory = 1024
	params2.GcpServerCPUs = 2
	params2.GcpServerTimeout = 30
	if err := WriteGcpResources(workDir2, params2); err != nil {
		t.Fatalf("WriteGcpResources: %v", err)
	}
	res2 := readJSONFile(t, filepath.Join(workDir2, "resources.tf.json"))
	spec2 := res2["resource"].(map[string]any)["google_cloud_run_service"].(map[string]any)["main"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)
	if got := spec2["timeout_seconds"].(float64); got != 30 {
		t.Errorf("timeout_seconds = %v, want 30", got)
	}
	limits2 := spec2["containers"].([]interface{})[0].(map[string]any)["resources"].(map[string]any)["limits"].(map[string]any)
	if limits2["memory"] != "1024Mi" || limits2["cpu"] != "2" {
		t.Errorf("limits = %v, want 1024Mi and 2", limits2)
	}
}

// TestGcpDomainMappingGatedOnCustomDomain verifies the domain mapping resource
// is generated when (and only when) the stage declares a CustomDomain, and that
// the enable_domain_mapping tfvar follows.
func TestGcpDomainMappingGatedOnCustomDomain(t *testing.T) {
	g := NewGenerator()

	domain := config.Env("app.example.com")

	// With a CustomDomain: mapping present + gate true.
	workDir := t.TempDir()
	params := gcpParams(workDir)
	params.CustomDomain = &domain
	if err := g.Prepare(workDir, params); err != nil {
		t.Fatalf("Prepare with domain: %v", err)
	}
	res := readJSONFile(t, filepath.Join(workDir, "resources.tf.json"))
	if _, ok := res["resource"].(map[string]any)["google_cloud_run_domain_mapping"]; !ok {
		t.Error("domain mapping resource missing when CustomDomain is set")
	}
	mapping := res["resource"].(map[string]any)["google_cloud_run_domain_mapping"].(map[string]any)["main"].(map[string]any)
	if got := mapping["spec"].(map[string]any)["route_name"]; got != "${google_cloud_run_service.main.name}" {
		t.Errorf("domain mapping spec.route_name = %v, want the service name reference", got)
	}
	if got := mapping["metadata"].(map[string]any)["namespace"]; got != "${var.project}" {
		t.Errorf("domain mapping metadata.namespace = %v, want the project reference", got)
	}
	vars := readJSONFile(t, filepath.Join(workDir, "gothic_vars.auto.tfvars.json"))
	if vars["enable_domain_mapping"] != true {
		t.Errorf("enable_domain_mapping = %v, want true", vars["enable_domain_mapping"])
	}
	envDoc := readJSONFile(t, filepath.Join(workDir, "env_resolved.tf.json"))
	if got := envDoc["locals"].(map[string]any)["custom_domain"]; got != "app.example.com" {
		t.Errorf("local.custom_domain = %v, want app.example.com", got)
	}
	// The resource-referencing outputs exist only with the mapping resource.
	domOut := readJSONFile(t, filepath.Join(workDir, "gothic_domain_outputs.tf.json"))
	domOutputs := domOut["output"].(map[string]any)
	for _, name := range []string{"custom_domain_record_name", "custom_domain_record_data"} {
		if _, ok := domOutputs[name]; !ok {
			t.Errorf("gothic_domain_outputs.tf.json missing output %s", name)
		}
	}
	if got := domOutputs["custom_domain_record_data"].(map[string]any)["value"]; got != "${one(google_cloud_run_domain_mapping.main[*].status[0].resource_records[0].rrdata)}" {
		t.Errorf("custom_domain_record_data = %v, want the resource_records rrdata reference", got)
	}

	// Without a CustomDomain: no mapping resource + gate false.
	workDir = t.TempDir()
	if err := g.Prepare(workDir, gcpParams(workDir)); err != nil {
		t.Fatalf("Prepare without domain: %v", err)
	}
	res = readJSONFile(t, filepath.Join(workDir, "resources.tf.json"))
	if _, ok := res["resource"].(map[string]any)["google_cloud_run_domain_mapping"]; ok {
		t.Error("domain mapping resource must be absent without CustomDomain")
	}
	vars = readJSONFile(t, filepath.Join(workDir, "gothic_vars.auto.tfvars.json"))
	if vars["enable_domain_mapping"] != false {
		t.Errorf("enable_domain_mapping = %v, want false", vars["enable_domain_mapping"])
	}
	// And the outputs that reference the mapping resource are not generated.
	if _, err := os.Stat(filepath.Join(workDir, "gothic_domain_outputs.tf.json")); !os.IsNotExist(err) {
		t.Error("gothic_domain_outputs.tf.json must be absent without CustomDomain")
	}
}

// TestGcpDNSZoneWritesRecordSets verifies the DNSZone path: with a declared
// pre-existing Cloud DNS zone the stack generates the stage domain's record
// sets (the GCP HostedZoneId analog) plus the zone data source; without the
// zone, and with the zone but no CustomDomain, nothing DNS-related is
// generated and the zone is never referenced.
func TestGcpDNSZoneWritesRecordSets(t *testing.T) {
	g := NewGenerator()
	sub := config.Env("gothic.bestlocalai.deals")

	// Basic profile + zone + subdomain domain: CNAME record set, apex A/AAAA
	// gated on the plan-time dns_name equality, and the zone data source.
	workDir := t.TempDir()
	params := gcpParams(workDir)
	params.GcpDNSZone = "bestlocalai-deals"
	params.CustomDomain = &sub
	if err := g.Prepare(workDir, params); err != nil {
		t.Fatalf("Prepare basic+zone: %v", err)
	}
	res := readJSONFile(t, filepath.Join(workDir, "resources.tf.json"))
	records, ok := res["resource"].(map[string]any)["google_dns_record_set"].(map[string]any)
	if !ok {
		t.Fatal("basic+zone: google_dns_record_set resource missing")
	}
	for _, name := range []string{"basic_apex_a", "basic_apex_aaaa", "basic_sub_cname"} {
		if _, ok := records[name]; !ok {
			t.Errorf("basic+zone: record set %s missing", name)
		}
	}
	cname := records["basic_sub_cname"].(map[string]any)
	if cname["type"] != "CNAME" {
		t.Errorf("basic_sub_cname type = %v, want CNAME", cname["type"])
	}
	if cname["managed_zone"] != "${var.gcp_dns_zone}" {
		t.Errorf("basic_sub_cname managed_zone = %v, want ${var.gcp_dns_zone}", cname["managed_zone"])
	}
	if cname["name"] != "${local.custom_domain}." {
		t.Errorf("basic_sub_cname name = %v, want ${local.custom_domain}.", cname["name"])
	}
	wantCnameExpr := `${[for r in one(google_cloud_run_domain_mapping.main[*].status[0].resource_records) : r.rrdata if r.type == "CNAME"]}`
	if got := cname["rrdatas"]; got != wantCnameExpr {
		t.Errorf("basic_sub_cname rrdatas = %v, want the mapping status CNAME expression", got)
	}
	apexA := records["basic_apex_a"].(map[string]any)
	if apexA["type"] != "A" {
		t.Errorf("basic_apex_a type = %v, want A", apexA["type"])
	}
	wantApexExpr := `${[for r in one(google_cloud_run_domain_mapping.main[*].status[0].resource_records) : r.rrdata if r.type == "A"]}`
	if got := apexA["rrdatas"]; got != wantApexExpr {
		t.Errorf("basic_apex_a rrdatas = %v, want the mapping status A expression", got)
	}
	want := "${\"${local.custom_domain}.\" == data.google_dns_managed_zone.user_zone.dns_name ? 1 : 0}"
	if apexA["count"] != want {
		t.Errorf("basic_apex_a count = %v, want %q", apexA["count"], want)
	}
	data, ok := res["data"].(map[string]any)["google_dns_managed_zone"].(map[string]any)["user_zone"].(map[string]any)
	if !ok {
		t.Fatal("basic+zone: google_dns_managed_zone data source missing")
	}
	if data["name"] != "${var.gcp_dns_zone}" || data["project"] != "${var.project}" {
		t.Errorf("zone data source = %v, want name=${var.gcp_dns_zone} project=${var.project}", data)
	}
	vars := readJSONFile(t, filepath.Join(workDir, "gothic_vars.auto.tfvars.json"))
	if vars["gcp_dns_zone"] != "bestlocalai-deals" {
		t.Errorf("tfvars gcp_dns_zone = %v, want bestlocalai-deals", vars["gcp_dns_zone"])
	}

	// CDN profile + zone: a single A record at the load balancer's reserved IP.
	workDir = t.TempDir()
	params = gcpParams(workDir)
	params.Serving = config.GCPCDNWithLoadBalancer
	params.GcpDNSZone = "bestlocalai-deals"
	params.CustomDomain = &sub
	if err := g.Prepare(workDir, params); err != nil {
		t.Fatalf("Prepare cdn+zone: %v", err)
	}
	res = readJSONFile(t, filepath.Join(workDir, "resources.tf.json"))
	records = res["resource"].(map[string]any)["google_dns_record_set"].(map[string]any)
	if len(records) != 1 {
		t.Fatalf("cdn+zone: record set count = %d, want 1 (%v)", len(records), records)
	}
	lb := records["cdn_lb"].(map[string]any)
	if lb["type"] != "A" {
		t.Errorf("cdn_lb type = %v, want A", lb["type"])
	}
	if got := lb["rrdatas"]; !equalStrings(got, []string{"${google_compute_global_address.lb_ip.address}"}) {
		t.Errorf("cdn_lb rrdatas = %v, want [${google_compute_global_address.lb_ip.address}]", got)
	}

	// No zone declared: no record sets and no zone data source, even with a
	// CustomDomain (the outputs-only contract stays).
	workDir = t.TempDir()
	params = gcpParams(workDir)
	params.CustomDomain = &sub
	if err := g.Prepare(workDir, params); err != nil {
		t.Fatalf("Prepare basic without zone: %v", err)
	}
	res = readJSONFile(t, filepath.Join(workDir, "resources.tf.json"))
	if _, ok := res["resource"].(map[string]any)["google_dns_record_set"]; ok {
		t.Error("no zone: google_dns_record_set must be absent")
	}
	if docData, ok := res["data"]; ok {
		if _, ok := docData.(map[string]any)["google_dns_managed_zone"]; ok {
			t.Error("no zone: google_dns_managed_zone data source must be absent")
		}
	}

	// Zone declared but the stage serves no CustomDomain: nothing DNS-related
	// is generated (the zone stays untouched).
	workDir = t.TempDir()
	params = gcpParams(workDir)
	params.GcpDNSZone = "bestlocalai-deals"
	if err := g.Prepare(workDir, params); err != nil {
		t.Fatalf("Prepare zone without domain: %v", err)
	}
	res = readJSONFile(t, filepath.Join(workDir, "resources.tf.json"))
	if _, ok := res["resource"].(map[string]any)["google_dns_record_set"]; ok {
		t.Error("zone without CustomDomain: google_dns_record_set must be absent")
	}
	if docData, ok := res["data"]; ok {
		if _, ok := docData.(map[string]any)["google_dns_managed_zone"]; ok {
			t.Error("zone without CustomDomain: google_dns_managed_zone data source must be absent")
		}
	}
}

// equalStrings reports whether v (a JSON-decoded []interface{}) equals want.
func equalStrings(v any, want []string) bool {
	got, ok := v.([]interface{})
	if !ok || len(got) != len(want) {
		return false
	}
	for i, e := range got {
		if s, ok := e.(string); !ok || s != want[i] {
			return false
		}
	}
	return true
}

// TestGcpRejectsSSMSecretsSources verifies that GCP env/domain values sourced
// from SSM or Secrets Manager fail generation loudly instead of emitting AWS
// data sources into a google-only stack.
func TestGcpRejectsSSMSecretsSources(t *testing.T) {
	g := NewGenerator()

	ssmVar := config.EnvValue{Source: config.SSMParamEnv, Value: "/app/secret"}
	workDir := t.TempDir()
	params := gcpParams(workDir)
	params.EnvVars["SECRET"] = ssmVar
	err := g.Prepare(workDir, params)
	if err == nil {
		t.Fatal("expected an error for an SSM-sourced ENV on GCP")
	}
	if !strings.Contains(err.Error(), "ENV") {
		t.Errorf("error should name the offending field, got: %v", err)
	}

	// Same restriction for the CustomDomain.
	secretDomain := config.EnvValue{Source: config.SecretsManagerEnv, Value: "app/domain"}
	workDir = t.TempDir()
	params = gcpParams(workDir)
	params.CustomDomain = &secretDomain
	err = g.Prepare(workDir, params)
	if err == nil {
		t.Fatal("expected an error for a Secrets Manager-sourced CustomDomain on GCP")
	}
	if !strings.Contains(err.Error(), "CustomDomain") {
		t.Errorf("error should name the offending field, got: %v", err)
	}
}

// TestGcpPrepareRequiresRegion verifies the clear failure when Region is unset.
// TestGcpPrepareRemovesStaleOutputs pins the work-dir hygiene: a file Gothic
// wrote in an earlier generate but no longer writes (e.g. the domain outputs
// of a Basic-profile stack, still on disk after switching to the CDN profile)
// must be removed by the next Prepare, because tofu reads every .tf.json in
// the dir and a stale reference to a now-undeclared resource breaks the plan.
func TestGcpPrepareRemovesStaleOutputs(t *testing.T) {
	g := NewGenerator()
	workDir := t.TempDir()

	// A stale file from a previous generate of another profile.
	if err := os.WriteFile(filepath.Join(workDir, "gothic_domain_outputs.tf.json"), []byte(`{"output":{}}`), 0644); err != nil {
		t.Fatalf("seeding the stale file: %v", err)
	}

	params := gcpParams(workDir)
	params.Serving = config.GCPCDNWithLoadBalancer
	if err := g.Prepare(workDir, params); err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if _, err := os.Stat(filepath.Join(workDir, "gothic_domain_outputs.tf.json")); !os.IsNotExist(err) {
		t.Error("stale gothic_domain_outputs.tf.json must be removed by Prepare")
	}

	// User infra files are never touched by the cleanup.
	workDir = t.TempDir()
	infra := filepath.Join(workDir, "infra")
	if err := os.MkdirAll(infra, 0755); err != nil {
		t.Fatalf("mkdir infra: %v", err)
	}
	if err := os.WriteFile(filepath.Join(infra, "extra.tf.json"), []byte(`{"resource":{}}`), 0644); err != nil {
		t.Fatalf("seeding infra: %v", err)
	}
	params = gcpParams(workDir)
	params.InfraDir = infra
	if err := g.Prepare(workDir, params); err != nil {
		t.Fatalf("Prepare with infra: %v", err)
	}
	if _, err := os.Stat(filepath.Join(workDir, "extra.tf.json")); err != nil {
		t.Error("user infra file must survive the cleanup")
	}
}

// TestGcpPrepareRequiresRegion pins the fail-fast on a missing region.
func TestGcpPrepareRequiresRegion(t *testing.T) {
	g := NewGenerator()
	workDir := t.TempDir()
	params := gcpParams(workDir)
	params.Region = ""
	err := g.Prepare(workDir, params)
	if err == nil || !strings.Contains(err.Error(), "region") {
		t.Fatalf("Prepare without region = %v, want a region error", err)
	}
}
