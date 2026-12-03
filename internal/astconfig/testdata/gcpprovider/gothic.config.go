package main

import gothic "github.com/gothicframework/core/config"

// A complete GCP selection: the parser must accept gothic.GCP and extract the
// project, region, serving profile, cache strategy and per-stage settings into the
// internal mirror types.
var Config = gothic.Config{
	ProjectName: "gcpproviderapp",
	Runtime: gothic.RuntimeConfig{
		CacheStrategy:         gothic.IN_MEMORY,
		LocalDevelopmentCache: gothic.IN_MEMORY,
		ServeStaticFiles:      gothic.DISK,
	},
	Deploy: &gothic.DeployConfig{
		Target: gothic.GCP,
		Providers: gothic.Providers{
			GCP: gothic.GCPProvider{
				Project: "my-app-prod",
				Region:  "southamerica-east1",
				DNSZone: "example-com",
				Serving: gothic.GCPCloudRunBasic,
				Stages: map[string]gothic.GCPStage{
					"dev": {
						ENV: map[string]gothic.EnvValue{
							"PORT": gothic.Env("8080"),
						},
					},
					"prod": {
						CustomDomain: gothic.Env("app.example.com"),
						ENV: map[string]gothic.EnvValue{
							"API_URL": gothic.Env("https://api.example.com"),
						},
					},
				},
			},
		},
	},
}
