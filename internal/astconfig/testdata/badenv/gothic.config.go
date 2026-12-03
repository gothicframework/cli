package main

import gothic "github.com/gothicframework/core/config"

var Config = gothic.Config{
	ProjectName: "badenv",
	Deploy: &gothic.DeployConfig{
		Target: gothic.AWS,
		Providers: gothic.Providers{
			AWS: gothic.AWSProvider{
				Region: "us-east-1",
				Stages: map[string]gothic.Stage{
					"dev": {
						ENV: map[string]gothic.EnvValue{
							"X": gothic.MysteryFunc("y"),
						},
					},
				},
			},
		},
	},
}
