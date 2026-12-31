import { defineRailway, project, service, volume } from "railway/iac";

// This repository manages only its own resources in the environment.
export const partial = "opencuotp";

export default defineRailway(() => {
  const data = volume("opencuotp-volume", { region: "us-east4-eqdc4a", sizeMB: 500 });
  const opencuotp = service("opencuotp", {
    build: { buildEnvironment: "V3", builder: "DOCKERFILE", dockerfilePath: "Dockerfile" },
    healthcheck: "/healthz",
    healthcheckTimeout: 60,
    replicas: { "us-east4-eqdc4a": 1 },
    volumeMounts: { "/data": data },
  });

  return project("opencuotp", {
    variables: { managed: false },
    resources: [opencuotp, data],
  });
});
