package main

import gothic "github.com/gothicframework/core/config"

// A complete GCP selection: the parser must accept gothic.GCP and extract the
// project, region and per-stage settings into the internal mirror types.
var Config = gothic.Config{
	ProjectName: "gcpproviderapp",
	Deploy: &gothic.DeployConfig{
		Provider: gothic.GCP,
		Providers: gothic.Providers{
			GCP: gothic.GCPProvider{
				Project: "my-app-prod",
				Region:  "southamerica-east1",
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
