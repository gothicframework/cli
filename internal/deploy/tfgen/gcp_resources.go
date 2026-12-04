package tfgen

import (
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/gothicframework/core/config"
)

// GcpResources returns the base resources.tf.json for GCP: the Cloud Run
// service, and the serving profile the stage declares:
//
//   - GCPCloudRunBasic (default): the container serves ./public from the image
//     (DISK) or from its embedded FS (EMBEDDED); the allUsers invoker makes the
//     service reachable at its run.app URL; a CustomDomain adds the Cloud Run
//     domain mapping with the Google-managed certificate.
//   - GCPCDNWithLoadBalancer: a global external Application Load Balancer
//     fronts the service through a serverless NEG, with Cloud CDN enabled on
//     the backend (the app's Cache-Control headers drive the edge), the
//     Google-managed certificate issued for the stage domain (DNS points at
//     the reserved IP), a private GCS bucket the app streams /public/* from,
//     the allUsers invoker letting the load balancer invoke the app, and the
//     service locked to the LB path by its ingress setting (the run.app URL
//     refuses everything).
//
// Everything the config object carries for GCP is materialized here:
//   - params.EnvVars  → the container's environment (on top of GOTHIC_PROVIDER)
//   - params.Serving → which profile's edge exists
//   - params.CustomDomain → basic: domain mapping; CDN: managed cert domain
//   - params.GcpDNSZone → the stage domain's DNS record set written into the
//     user's pre-existing Cloud DNS zone (both profiles; AWS HostedZoneId analog)
//   - params.Project/Region → provider wiring (main.tf.json)
//
// Key differences from AWS:
//   - Cloud Run service instead of Lambda Function
//   - GAR instead of ECR
//   - GCS bucket instead of S3
//   - No CloudFront (the GCP CDN profile uses Cloud CDN behind its own LB)
//   - No VPC attachment needed (Cloud Run handles networking)
//
// Memory, timeout, and concurrency use Cloud Run's service defaults; the
// container maps HTTP port 8080 (the Cloud Run $PORT contract).
func GcpResources(params TfGenParams) map[string]interface{} {
	service := map[string]interface{}{
		"name":     "${var.service_name}",
		"location": "${var.region}",
		"template": map[string]interface{}{
			"spec": gcpServiceSpec(params),
		},
	}
	if params.Serving == config.GCPCDNWithLoadBalancer {
		// Only the load balancer may reach the service: the ingress setting
		// refuses public traffic on the run.app URL while accepting the
		// LB-routed requests (Google's current recommendation for the LB +
		// Cloud Run integration). IAM is a separate gate: the allUsers
		// invoker below grants anonymous CALLERS, and this annotation is
		// what locks the service to the LB path.
		service["metadata"] = map[string]interface{}{
			"annotations": map[string]interface{}{
				"run.googleapis.com/ingress": "internal-and-cloud-load-balancing",
			},
		}
	}
	resources := map[string]interface{}{
		// Cloud Run service — the main compute on every profile.
		"google_cloud_run_service": map[string]interface{}{
			"main": service,
		},
	}
	if params.Serving == config.GCPCDNWithLoadBalancer {
		addGcpCdnStack(resources, params)
		addGcpDNSRecordSets(resources, params)
		return resources
	}

	// Basic profile: the service faces the internet directly (no load
	// balancer in this stack), so it must accept anonymous requests:
	// roles/run.invoker to allUsers is what makes the deployed site reachable
	// at its URL.
	resources["google_cloud_run_service_iam_member"] = map[string]interface{}{
		"public": map[string]interface{}{
			"service":  "${google_cloud_run_service.main.name}",
			"location": "${var.region}",
			"role":     "roles/run.invoker",
			"member":   "allUsers",
		},
	}

	// Custom domain: the Cloud Run domain mapping provisions the Google-managed
	// TLS certificate (the user points DNS at the emitted record). Gated on the
	// plan-time enable_domain_mapping boolean; the domain VALUE is resolved into
	// local.custom_domain by env resolution. spec.route_name is the NAME of the
	// Cloud Run service the mapping applies to (the provider requires it; the
	// status URL and the DNS records come back in the mapping's status).
	if params.CustomDomain != nil {
		resources["google_cloud_run_domain_mapping"] = map[string]interface{}{
			"main": map[string]interface{}{
				"count":    "${var.enable_domain_mapping ? 1 : 0}",
				"location": "${var.region}",
				"name":     "${local.custom_domain}",
				// Knative metadata: the namespace must equal the project ID
				// (or number) on managed Cloud Run; the object's name IS the
				// domain, carried by the top-level name attribute.
				"metadata": map[string]interface{}{
					"namespace": "${var.project}",
				},
				"spec": map[string]interface{}{
					"route_name": "${google_cloud_run_service.main.name}",
				},
			},
		}
	}

	// The stage domain's DNS records, written into the user's pre-existing
	// Cloud DNS zone when the config declares one (no-op otherwise: the
	// stage outputs carry the records to create by hand).
	addGcpDNSRecordSets(resources, params)

	return resources
}

// Cloud Run platform minima the deploy writes explicitly, so the stack never
// inherits a silent platform default: memory, vCPUs and the request timeout.
const (
	gcpMinMemoryMiB  = 512
	gcpMinCPUs       = 1
	gcpMinTimeoutSec = 60
)

// gcpServerLimits resolves the container limits the stack declares: the
// configured value, or the platform minimum when the config leaves it at zero.
func gcpServerLimits(params TfGenParams) (memoryMiB, cpus, timeoutSec int) {
	memoryMiB = params.GcpServerMemory
	if memoryMiB <= 0 {
		memoryMiB = gcpMinMemoryMiB
	}
	cpus = params.GcpServerCPUs
	if cpus <= 0 {
		cpus = gcpMinCPUs
	}
	timeoutSec = params.GcpServerTimeout
	if timeoutSec <= 0 {
		timeoutSec = gcpMinTimeoutSec
	}
	return memoryMiB, cpus, timeoutSec
}

// gcpServiceSpec builds the Cloud Run template spec. The container limits are
// always explicit (the platform minimum when the config leaves them at zero).
// On the CDN profile the container runs as the app service account, so the
// metadata-server token it obtains carries exactly the bucket-reader grant of
// that account (least privilege, no key file ever born).
func gcpServiceSpec(params TfGenParams) map[string]interface{} {
	memoryMiB, cpus, timeoutSec := gcpServerLimits(params)
	spec := map[string]interface{}{
		"container_concurrency": 100,
		"timeout_seconds":       timeoutSec,
		"containers": []interface{}{
			map[string]interface{}{
				"image": "${var.gcp_image_uri}",
				"ports": []interface{}{
					map[string]interface{}{
						"container_port": 8080,
					},
				},
				"resources": map[string]interface{}{
					"limits": map[string]interface{}{
						"memory": fmt.Sprintf("%dMi", memoryMiB),
						"cpu":    strconv.Itoa(cpus),
					},
				},
				"env": gcpEnvList(params),
			},
		},
	}
	if params.Serving == config.GCPCDNWithLoadBalancer {
		spec["service_account_name"] = "${google_service_account.app.email}"
	}
	return spec
}

// gcpServiceAccountID derives the app service account's account_id, which the
// GCP API caps at 30 characters: the service name (project-stage-suffix) plus
// "-app" can exceed it. The derivation keeps the head of the name and its
// unique deterministic suffix (the last 8 characters), so the id stays
// deterministic and collision-free within the project.
func gcpServiceAccountID(serviceName string) string {
	id := serviceName + "-app"
	if len(id) <= 30 {
		return id
	}
	const (
		maxID = 30
		tail  = 8
	)
	head := maxID - len("-app") - tail
	return serviceName[:head] + serviceName[len(serviceName)-tail:] + "-app"
}

// addGcpCdnStack materializes the CDN profile's edge: the private bucket, the
// app service account (bucket reader only), the serverless NEG fronting the
// Cloud Run service, the global backend service with Cloud CDN enabled, the
// url map, the managed certificate, the HTTPS proxy, the reserved IP and the
// forwarding rule. The app's own Cache-Control headers drive the edge cache
// (cache_mode USE_ORIGIN_HEADERS), and the deploy invalidates it at the end.
// The domain maps here, not to the service: DNS points at the reserved IP and
// the Google-managed certificate is issued for it, so no Cloud Run domain
// mapping exists in this profile.
func addGcpCdnStack(resources map[string]interface{}, params TfGenParams) {
	// The invoker grant: serverless NEG requests arrive at the service with
	// no caller identity, so the allUsers invoker is what lets the load
	// balancer invoke the app at all (without it the LB path answers 403).
	// The public surface is still locked down by the service's ingress
	// annotation: only LB-routed traffic is accepted.
	resources["google_cloud_run_service_iam_member"] = map[string]interface{}{
		"public": map[string]interface{}{
			"service":  "${google_cloud_run_service.main.name}",
			"location": "${var.region}",
			"role":     "roles/run.invoker",
			"member":   "allUsers",
		},
	}
	// GCS bucket for the synced /public/* assets. It stays private: the
	// deploy writes objects with its own deploy-time credentials, and the only
	// reader is the app service account that streams them on /public/*.
	resources["google_storage_bucket"] = map[string]interface{}{
		"main": map[string]interface{}{
			"name":          "${var.bucket_name}",
			"location":      "${var.region}",
			"storage_class": "STANDARD",
		},
	}
	// The app's least-privilege identity: objectViewer on its own bucket and
	// nothing else. On Cloud Run the metadata server issues its token, so no
	// service-account key file is ever created.
	resources["google_service_account"] = map[string]interface{}{
		"app": map[string]interface{}{
			"account_id":   gcpServiceAccountID(params.LambdaName),
			"display_name": "${var.service_name} app",
		},
	}
	resources["google_storage_bucket_iam_member"] = map[string]interface{}{
		"app_viewer": map[string]interface{}{
			"bucket": "${google_storage_bucket.main.name}",
			"role":   "roles/storage.objectViewer",
			"member": "serviceAccount:${google_service_account.app.email}",
		},
	}
	// Public access is refused by the service's ingress setting (internal
	// and Cloud Load Balancing): no anonymous traffic reaches the app through
	// the run.app URL in this profile; everything arrives through the edge.
	// Serverless NEG: the LB's backend group pointing at the Cloud Run service.
	resources["google_compute_region_network_endpoint_group"] = map[string]interface{}{
		"neg": map[string]interface{}{
			"name":                  "${var.service_name}-neg",
			"region":                "${var.region}",
			"network_endpoint_type": "SERVERLESS",
			"cloud_run": map[string]interface{}{
				"service": "${google_cloud_run_service.main.name}",
			},
		},
	}
	// Global backend service with the CDN enabled; the origin (the app)
	// dictates what the edge caches through its Cache-Control headers.
	// The scheme must be EXTERNAL_MANAGED on both the backend service and the
	// forwarding rule: it is the scheme of the global external ALB that fronts
	// the serverless NEG, and the whole proxy chain must agree on it.
	// signed_url_cache_max_age_sec is declared explicitly (0, the default):
	// the provider requires one of it or cache_key_policy when cdn_policy
	// is present, and signed URLs are not in use here.
	resources["google_compute_backend_service"] = map[string]interface{}{
		"main": map[string]interface{}{
			"name":       "${var.service_name}-backend",
			"protocol":   "HTTPS",
			"enable_cdn": true,
			"load_balancing_scheme": "EXTERNAL_MANAGED",
			"cdn_policy": map[string]interface{}{
				"cache_mode":                   "USE_ORIGIN_HEADERS",
				"signed_url_cache_max_age_sec": 0,
			},
			"backend": []interface{}{
				map[string]interface{}{
					"group": "${google_compute_region_network_endpoint_group.neg.id}",
				},
			},
		},
	}
	resources["google_compute_url_map"] = map[string]interface{}{
		"main": map[string]interface{}{
			"name":            "${var.service_name}-url-map",
			"default_service": "${google_compute_backend_service.main.id}",
		},
	}
	resources["google_compute_managed_ssl_certificate"] = map[string]interface{}{
		"main": map[string]interface{}{
			// The name is keyed on the stage domain: changing the domain
			// issues a NEW certificate under a new name instead of reusing
			// the old one's name (a create-before-destroy replacement with
			// an identical name collides with the still-live old object).
			"name": "${var.service_name}-cert-${substr(sha256(local.custom_domain), 0, 8)}",
			"managed": map[string]interface{}{
				"domains": []interface{}{"${local.custom_domain}"},
			},
			// Create the new certificate BEFORE destroying the old one: the
			// HTTPS proxy keeps referencing the old certificate until its
			// own update to the new certificate lands, and a plain
			// delete-then-create fails with resourceInUseByAnotherResource.
			"lifecycle": map[string]interface{}{
				"create_before_destroy": true,
			},
		},
	}
	resources["google_compute_target_https_proxy"] = map[string]interface{}{
		"main": map[string]interface{}{
			"name":             "${var.service_name}-https-proxy",
			"url_map":          "${google_compute_url_map.main.id}",
			"ssl_certificates": []interface{}{"${google_compute_managed_ssl_certificate.main.id}"},
		},
	}
	resources["google_compute_global_address"] = map[string]interface{}{
		"lb_ip": map[string]interface{}{
			"name": "${var.service_name}-lb-ip",
		},
	}
	resources["google_compute_global_forwarding_rule"] = map[string]interface{}{
		"main": map[string]interface{}{
			"name":        "${var.service_name}-fr",
			"load_balancing_scheme": "EXTERNAL_MANAGED",
			"target":      "${google_compute_target_https_proxy.main.id}",
			"ip_address":  "${google_compute_global_address.lb_ip.id}",
			"ip_protocol": "TCP",
			"port_range":  "443",
		},
	}
}

// addGcpDNSRecordSets writes the stage domain's DNS records into the user's
// pre-existing Cloud DNS managed zone (Deploy.Providers.GCP.DNSZone, the
// zone's NAME in the Cloud DNS project, the GCP equivalent of the AWS
// HostedZoneId path). The zone belongs to the user: the stack never creates a
// zone and never touches nameservers; it only writes, and on delete destroys,
// the record set that serves the stage domain. No-op unless the config
// declares BOTH the zone and a CustomDomain: DNS managed outside Cloud DNS is
// never touched, and the stage outputs keep telling what to point where.
//
// The record shape follows the serving profile:
//   - CDN: one A record at the load balancer's reserved IP.
//   - Basic: the Cloud Run domain mapping's serving records. A zone apex
//     domain (the domain equals the zone's dns_name) gets Cloud Run's apex
//     A/AAAA records; a subdomain gets the ghs.googlehosted.com CNAME. The
//     apex test reads the zone's real dns_name through the
//     google_dns_managed_zone data source, which depends only on vars and is
//     therefore resolvable at plan time (count needs that).
func addGcpDNSRecordSets(resources map[string]interface{}, params TfGenParams) {
	if params.GcpDNSZone == "" || params.CustomDomain == nil {
		return
	}
	if params.Serving == config.GCPCDNWithLoadBalancer {
		resources["google_dns_record_set"] = map[string]interface{}{
			"cdn_lb": map[string]interface{}{
				"name":         "${local.custom_domain}.",
				"managed_zone": "${var.gcp_dns_zone}",
				"type":         "A",
				"ttl":          300,
				"rrdatas":      []interface{}{"${google_compute_global_address.lb_ip.address}"},
			},
		}
		return
	}
	apexCount := `${"${local.custom_domain}." == data.google_dns_managed_zone.user_zone.dns_name ? 1 : 0}`
	subCount := `${"${local.custom_domain}." != data.google_dns_managed_zone.user_zone.dns_name ? 1 : 0}`
	// Every record value mirrors the mapping's own status.resource_records:
	// Google dictates the exact set per domain shape (for apex domains four A
	// and four AAAA addresses that rotate over time, for subdomains the CNAME
	// target), so hardcoding a snapshot would leave the certificate validation
	// waiting forever on records that no longer match.
	resources["google_dns_record_set"] = map[string]interface{}{
		// Zone apex: the mapping's A records, read straight from its status.
		"basic_apex_a": map[string]interface{}{
			"count":        apexCount,
			"name":         "${local.custom_domain}.",
			"managed_zone": "${var.gcp_dns_zone}",
			"type":         "A",
			"ttl":          300,
			"rrdatas":      `${[for r in one(google_cloud_run_domain_mapping.main[*].status[0].resource_records) : r.rrdata if r.type == "A"]}`,
		},
		"basic_apex_aaaa": map[string]interface{}{
			"count":        apexCount,
			"name":         "${local.custom_domain}.",
			"managed_zone": "${var.gcp_dns_zone}",
			"type":         "AAAA",
			"ttl":          300,
			"rrdatas":      `${[for r in one(google_cloud_run_domain_mapping.main[*].status[0].resource_records) : r.rrdata if r.type == "AAAA"]}`,
		},
		// Subdomain: the mapping's CNAME target, read straight from its status.
		"basic_sub_cname": map[string]interface{}{
			"count":        subCount,
			"name":         "${local.custom_domain}.",
			"managed_zone": "${var.gcp_dns_zone}",
			"type":         "CNAME",
			"ttl":          300,
			"rrdatas":      `${[for r in one(google_cloud_run_domain_mapping.main[*].status[0].resource_records) : r.rrdata if r.type == "CNAME"]}`,
		},
	}
}

// gcpEnvList builds the container's env list: every config ENV entry resolved
// through local.env_vars (raw values land here as plain strings; GCP rejects
// SSM/Secrets Manager sources at resolution time), plus GOTHIC_PROVIDER
// telling the runtime it's running on GCP. On the CDN profile the bucket name
// rides as GOTHIC_ASSETS_BUCKET so the app streams /public/* from it. Every
// GCP deploy stamps the build version so the layout and the page-wasm
// bootstrap append it as ?v= to /public/* asset URLs.
func gcpEnvList(params TfGenParams) []interface{} {
	env := []interface{}{
		map[string]interface{}{
			"name":  "GOTHIC_PROVIDER",
			"value": "GCP",
		},
	}
	if params.AssetsVersion != "" {
		env = append(env, map[string]interface{}{
			"name":  "GOTHIC_ASSETS_VERSION",
			"value": params.AssetsVersion,
		})
	}
	keys := make([]string, 0, len(params.EnvVars))
	for k := range params.EnvVars {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		env = append(env, map[string]interface{}{
			"name":  k,
			"value": fmt.Sprintf(`local.env_vars["%s"]`, k),
		})
	}
	if params.Serving == config.GCPCDNWithLoadBalancer {
		env = append(env, map[string]interface{}{
			"name":  "GOTHIC_ASSETS_BUCKET",
			"value": "${var.bucket_name}",
		})
	}
	return env
}

// GcpDataSources returns the data sources the stack needs. The managed-zone
// data source (basic profile + declared DNSZone + CustomDomain) resolves the
// zone's dns_name so the generated record sets can tell a zone apex from a
// subdomain; it depends only on vars, so its values are known at plan time.
// The CDN profile's record is always the LB IP's A record, so it never
// consults the zone.
func GcpDataSources(params TfGenParams) map[string]interface{} {
	data := map[string]interface{}{}
	if params.GcpDNSZone != "" && params.CustomDomain != nil && params.Serving == config.GCPCloudRunBasic {
		data["google_dns_managed_zone"] = map[string]interface{}{
			"user_zone": map[string]interface{}{
				"name":    "${var.gcp_dns_zone}",
				"project": "${var.project}",
			},
		}
	}
	if len(data) == 0 {
		return nil
	}
	return data
}

// WriteGcpResources writes resources.tf.json into workDir from GcpResources.
// The GCP resource set is generated rather than embedded because the container
// env list depends on the stage's config ENV entries.
func WriteGcpResources(workDir string, params TfGenParams) error {
	doc := map[string]any{"resource": GcpResources(params)}
	if data := GcpDataSources(params); data != nil {
		doc["data"] = data
	}
	return writeJSON(filepath.Join(workDir, "resources.tf.json"), doc)
}

// WriteGcpOutputs writes gothic_outputs.tf.json for GCP: a `locals` block
// re-exporting the Gothic stack's key resource attributes under STABLE
// `gothic_*` names. This is the public contract user infra/ files build
// against (attaching a Cloud Armor policy, granting a service account access
// to the bucket) — it decouples them from Gothic's internal resource
// addresses, which may change. The bucket local exists only when the profile
// has a bucket (the CDN profile); tofu validates resource references
// statically, so a basic-profile stack must not reference the absent bucket.
func WriteGcpOutputs(workDir string, hasBucket bool) error {
	locals := map[string]any{
		"gothic_service_name": "${google_cloud_run_service.main.name}",
		"gothic_service_url":  "${google_cloud_run_service.main.status[0].url}",
	}
	if hasBucket {
		locals["gothic_bucket_name"] = "${google_storage_bucket.main.name}"
	}
	return writeJSON(filepath.Join(workDir, "gothic_outputs.tf.json"), map[string]any{"locals": locals})
}

// WriteGcpDomainOutputs writes gothic_domain_outputs.tf.json: the two stack
// outputs that reference the google_cloud_run_domain_mapping resource. The file
// is generated only when the stage declares a CustomDomain, because tofu
// validates resource references statically and an always-present output pointing
// at a never-generated resource fails apply outright (the embedded
// outputs.tf.json carries no such references).
func WriteGcpDomainOutputs(workDir string, enableDomainMapping bool) error {
	if !enableDomainMapping {
		return nil
	}
	return writeJSON(filepath.Join(workDir, "gothic_domain_outputs.tf.json"), map[string]any{
		"output": map[string]any{
			"custom_domain_record_name": map[string]any{
				"value": "${one(google_cloud_run_domain_mapping.main[*].status[0].resource_records[0].name)}",
			},
			// The rrdata lives inside status.resource_records (the Cloud Run
			// API shape the provider mirrors: {name, rrdata, type} entries).
			"custom_domain_record_data": map[string]any{
				"value": "${one(google_cloud_run_domain_mapping.main[*].status[0].resource_records[0].rrdata)}",
			},
		},
	})
}

// WriteGcpBucketOutputs writes gothic_bucket_outputs.tf.json: the stack output
// carrying the private asset bucket's name. The file is generated only when the
// serving profile has a bucket (the CDN profile); tofu validates resource
// references statically and an always-present output pointing at a
// never-generated resource fails apply outright.
func WriteGcpBucketOutputs(workDir string, hasBucket bool) error {
	if !hasBucket {
		return nil
	}
	return writeJSON(filepath.Join(workDir, "gothic_bucket_outputs.tf.json"), map[string]any{
		"output": map[string]any{
			"gcs_bucket_name": map[string]any{
				"value": "${google_storage_bucket.main.name}",
			},
		},
	})
}

// WriteGcpCdnOutputs writes gothic_cdn_outputs.tf.json: the CDN profile's
// stack outputs. The file is generated only for that profile; tofu validates
// resource references statically and an always-present output pointing at a
// never-generated resource fails apply outright.
func WriteGcpCdnOutputs(workDir string, hasCdn bool) error {
	if !hasCdn {
		return nil
	}
	return writeJSON(filepath.Join(workDir, "gothic_cdn_outputs.tf.json"), map[string]any{
		"output": map[string]any{
			// The IP the stage's DNS records must point at (A/AAAA for the
			// stage's CustomDomain).
			"lb_ip": map[string]any{
				"value": "${google_compute_global_address.lb_ip.address}",
			},
			// The url map the deploy invalidates after every asset sync.
			"cdn_url_map_name": map[string]any{
				"value": "${google_compute_url_map.main.name}",
			},
			// The managed certificate the deploy waits on after apply: its
			// issuance is asynchronous, and the edge serves HTTPS only once
			// the certificate is ACTIVE.
			"ssl_certificate_name": map[string]any{
				"value": "${google_compute_managed_ssl_certificate.main.name}",
			},
		},
	})
}

// gcpResolve turns an EnvValue into the tf expression the GCP config uses.
// Only raw literals are supported today: GCP data-source resolution (Secret
// Manager backed ENV and domains) is not wired, and silently producing an AWS
// data-source reference in a google-only stack would break at plan time — so an
// SSM/Secrets Manager source fails loudly instead.
func gcpResolve(kind, key string, v config.EnvValue) (string, error) {
	switch v.Source {
	case config.SSMParamEnv, config.SecretsManagerEnv:
		return "", fmt.Errorf("%s %q uses a source GCP cannot resolve (only gothic.Env raw values are supported on GCP yet)", kind, key)
	default: // RawEnv
		return v.Value, nil
	}
}

// GcpEnvLocals resolves the stage's ENV map into the locals.env_vars values,
// failing loudly when a value uses a source GCP cannot resolve.
func GcpEnvLocals(env map[string]config.EnvValue) (map[string]string, error) {
	out := make(map[string]string, len(env))
	for k, v := range env {
		expr, err := gcpResolve("ENV", k, v)
		if err != nil {
			return nil, err
		}
		out[k] = expr
	}
	return out, nil
}

// GcpDomainLocal resolves the custom-domain EnvValue into local.custom_domain,
// with the same raw-only restriction as the env entries. An empty string keeps
// resources that reference the local resolvable when no domain is declared.
func GcpDomainLocal(v *config.EnvValue) (string, error) {
	if v == nil {
		return "", nil
	}
	return gcpResolve("CustomDomain", "custom_domain", *v)
}

// QuoteBracketKey wraps a locals map key into the bracket interpolation
// local.env_vars["K"] — safe for keys that are not valid TF identifiers.
func QuoteBracketKey(key string) string {
	return `local.env_vars["` + strings.ReplaceAll(key, `"`, `\"`) + `"]`
}
