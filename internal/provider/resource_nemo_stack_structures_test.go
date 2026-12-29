package provider

import (
	"reflect"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
)

// dockerProviderBlock has what a stack on a Docker takes from the provider
// block. It also has a cluster, which such a stack does not use.
const dockerProviderBlock = `{
	"host": "tcp://10.0.0.1:2376",
	"tls": {
		"ca": {"path": "ca.pem"},
		"cert": {"path": "cert.pem"},
		"key": {"env": "DOCKER_KEY"}
	},
	"kubernetes": {"kubeconfig": {"env": "KUBECONFIG_TEXT"}}
}`

// shopConfiguration sets every attribute that goes into the manifest of a stack
// on a Docker.
const shopConfiguration = `{
	"name": "shop",
	"remote": "docker://ghcr.io/shop/{{ .Component }}:{{ .Version }}",
	"target": {
		"orchestrator": "swarm",
		"socket": "/run/user/1000/docker.sock",
		"images": "load",
		"volumes": {
			"data": {
				"driver": "local",
				"options": {"type": "nfs", "device": ":/{{.Name}}", "o": null},
				"provision": {
					"directory": "{{.Stack}}/{{.Name}}",
					"volume": {"driver": "local", "options": {"type": "nfs"}}
				}
			}
		}
	},
	"installer": {"deadline": "20m"},
	"parameters": {"region": "eu1"},
	"parameters_wo": {"admin-password": "s3cret"},
	"parameters_wo_version": "1",
	"credentials": {"vendor-token": {"env": "VENDOR_TOKEN"}},
	"installations": {
		"api": {
			"version": "1.4.0",
			"repository": "ghcr.io/other/api",
			"parameters": {"log-level": "info", "unset": null},
			"parameters_wo": {"payment-key": "k1"},
			"parameters_wo_version": "2",
			"credentials": {"tls-key": {"value_wo": "k3y", "value_wo_version": "3"}},
			"dependencies": {"db": "database"},
			"override": "services: {}\n"
		},
		"database": {
			"external": {
				"repository": "ghcr.io/shop/postgres",
				"outputs": {
					"url": {"value": "postgres://db"},
					"password": {"command": "read-password"}
				}
			}
		},
		"worker": {"file": "worker/bundle.json"}
	}
}`

// networksConfiguration sets every attribute of a network and of a volume.
const networksConfiguration = `{
	"name": "shop",
	"target": {"orchestrator": "swarm"},
	"networks": {
		"default": {
			"driver": "overlay",
			"driver_opts": {"encrypted": "true", "unset": null},
			"internal": false,
			"attachable": true,
			"enable_ipv4": true,
			"enable_ipv6": false,
			"ipam": {
				"driver": "default",
				"options": {"foo": "bar"},
				"config": [
					{
						"subnet": "10.20.0.0/20",
						"ip_range": "10.20.1.0/24",
						"gateway": "10.20.0.1",
						"aux_addresses": {"router": "10.20.0.2"}
					}
				]
			},
			"labels": {"team": "shop"}
		},
		"proxy": {"external": true, "name": "shared-proxy"}
	},
	"volumes": {
		"data": {
			"name": "shop-data",
			"driver": "local",
			"driver_opts": {"type": "none", "o": "bind", "device": "/srv/shop/data"},
			"labels": {"team": "shop"}
		},
		"media": {"external": true}
	},
	"installations": {"api": {"version": "1.4.0"}}
}`

func decodeStackModel(t *testing.T, document string) nemoStackResourceModel {
	t.Helper()
	var resp resource.SchemaResponse
	(&nemoStackResource{engine: newTestEngine(t)}).Schema(t.Context(), resource.SchemaRequest{}, &resp)
	configuration := tfsdk.Config{
		Schema: resp.Schema,
		Raw:    decodeValue(t, document, resp.Schema.Type().TerraformType(t.Context())),
	}
	var model nemoStackResourceModel
	diags := configuration.Get(t.Context(), &model)
	if diags.HasError() {
		t.Fatal(diags)
	}
	return model
}

func TestExpandConfiguration(t *testing.T) {
	testCases := []struct {
		name             string
		providerBlock    string
		configuration    string
		expectedManifest string
	}{
		{
			name:          "every attribute, on a Docker",
			providerBlock: dockerProviderBlock,
			configuration: shopConfiguration,
			expectedManifest: `credentials:
    - name: vendor-token
      source:
        env: VENDOR_TOKEN
installations:
    - bundle:
        repository: ghcr.io/other/api
        version: 1.4.0
      credentials:
        - name: tls-key
          source:
            value: k3y
      dependencies:
        db: database
      name: api
      override: |
        services: {}
      parameters:
        log-level: info
        payment-key:
            value: k1
      sensitive:
        - payment-key
        - admin-password
    - external:
        outputs:
            password:
                command: read-password
            url:
                value: postgres://db
        repository: ghcr.io/shop/postgres
      name: database
    - bundle:
        file: worker/bundle.json
      name: worker
      sensitive:
        - admin-password
installer:
    deadline: 20m0s
name: shop
parameters:
    admin-password:
        value: s3cret
    region: eu1
remote: docker://ghcr.io/shop/{{ .Component }}:{{ .Version }}
schemaVersion: 1
target:
    host: tcp://10.0.0.1:2376
    images: load
    orchestrator: swarm
    socket: /run/user/1000/docker.sock
    tls:
        ca:
            path: ca.pem
        cert:
            path: cert.pem
        key:
            env: DOCKER_KEY
    volumes:
        data:
            driver: local
            options:
                device: :/{{.Name}}
                type: nfs
            provision:
                directory: '{{.Stack}}/{{.Name}}'
                volume:
                    driver: local
                    options:
                        type: nfs
`,
		},
		{
			name: "every setting, on a cluster",
			providerBlock: `{
				"host": "ssh://of-other-stacks",
				"kubernetes": {"kubeconfig": {"path": "kubeconfig"}, "context": "production"},
				"installer": {"kubernetes": {"kubeconfig": {"env": "KUBECONFIG_TEXT"}, "context": "tools"}}
			}`,
			configuration: `{
				"name": "shop",
				"target": {"orchestrator": "kubernetes", "kubernetes": {"context": "staging"}},
				"installer": {
					"driver": "kubernetes",
					"kubernetes": {
						"namespace": "nemo",
						"ttl": "2h",
						"grace_period": "10s",
						"gill_image": "registry.example.com/gill:1"
					}
				},
				"installations": {"ingress": {"version": "1.0.0"}}
			}`,
			expectedManifest: `installations:
    - bundle:
        version: 1.0.0
      name: ingress
installer:
    driver: kubernetes
    kubernetes:
        context: tools
        gillImage: registry.example.com/gill:1
        gracePeriod: 10s
        kubeconfig:
            env: KUBECONFIG_TEXT
        namespace: nemo
        ttl: 2h
name: shop
schemaVersion: 1
target:
    kubernetes:
        context: staging
        kubeconfig:
            path: kubeconfig
    orchestrator: kubernetes
`,
		},
		{
			name:          "a stack with its own docker context, which has its own TLS",
			providerBlock: dockerProviderBlock,
			configuration: `{
				"name": "shop",
				"target": {"orchestrator": "compose", "context": "staging"},
				"installations": {"api": {"version": "1.4.0"}}
			}`,
			expectedManifest: `installations:
    - bundle:
        version: 1.4.0
      name: api
name: shop
schemaVersion: 1
target:
    context: staging
    orchestrator: compose
`,
		},
		{
			name:          "a stack without a target, whose installers run on a Docker",
			providerBlock: `{"host": "ssh://build"}`,
			configuration: `{
				"name": "dns",
				"installations": {"zone": {"version": "1.0.0"}}
			}`,
			expectedManifest: `installations:
    - bundle:
        version: 1.0.0
      name: zone
name: dns
schemaVersion: 1
target:
    host: ssh://build
`,
		},
		{
			name: "a stack with its own host, which receives the TLS files",
			providerBlock: `{
				"host": "tcp://of-other-stacks:2376",
				"tls": {"ca": {"command": "read-ca"}}
			}`,
			configuration: `{
				"name": "shop",
				"target": {"orchestrator": "swarm", "host": "tcp://its-own:2376"},
				"installations": {"api": {"version": "1.4.0"}}
			}`,
			expectedManifest: `installations:
    - bundle:
        version: 1.4.0
      name: api
name: shop
schemaVersion: 1
target:
    host: tcp://its-own:2376
    orchestrator: swarm
    tls:
        ca:
            command: read-ca
`,
		},
		{
			name:          "a stack with its own host, which has no TLS",
			providerBlock: dockerProviderBlock,
			configuration: `{
				"name": "shop",
				"target": {"orchestrator": "swarm", "host": "unix:///var/run/docker.sock"},
				"installations": {"api": {"version": "1.4.0"}}
			}`,
			expectedManifest: `installations:
    - bundle:
        version: 1.4.0
      name: api
name: shop
schemaVersion: 1
target:
    host: unix:///var/run/docker.sock
    orchestrator: swarm
`,
		},
		{
			name: "the docker context of the provider block",
			providerBlock: `{
				"context": "production",
				"tls": {"ca": {"path": "ca.pem"}}
			}`,
			configuration: `{
				"name": "shop",
				"target": {"orchestrator": "swarm"},
				"installations": {"api": {"version": "1.4.0"}}
			}`,
			expectedManifest: `installations:
    - bundle:
        version: 1.4.0
      name: api
name: shop
schemaVersion: 1
target:
    context: production
    orchestrator: swarm
`,
		},
		{
			name: "the cluster that a stack chooses for its installers",
			providerBlock: `{
				"kubernetes": {"kubeconfig": {"value": "text"}, "context": "production"},
				"installer": {"kubernetes": {"context": "tools"}}
			}`,
			configuration: `{
				"name": "shop",
				"target": {"orchestrator": "kubernetes"},
				"installer": {
					"driver": "kubernetes",
					"kubernetes": {"namespace": "nemo", "context": "staging"}
				},
				"installations": {"ingress": {"version": "1.0.0"}}
			}`,
			expectedManifest: `installations:
    - bundle:
        version: 1.0.0
      name: ingress
installer:
    driver: kubernetes
    kubernetes:
        context: staging
        namespace: nemo
name: shop
schemaVersion: 1
target:
    kubernetes:
        context: production
        kubeconfig:
            value: text
    orchestrator: kubernetes
`,
		},
		{
			name:          "networks and volumes",
			providerBlock: `{}`,
			configuration: networksConfiguration,
			expectedManifest: `installations:
    - bundle:
        version: 1.4.0
      name: api
name: shop
networks:
    default:
        attachable: true
        driver: overlay
        driver_opts:
            encrypted: "true"
        enable_ipv4: true
        enable_ipv6: false
        internal: false
        ipam:
            config:
                - aux_addresses:
                    router: 10.20.0.2
                  gateway: 10.20.0.1
                  ip_range: 10.20.1.0/24
                  subnet: 10.20.0.0/20
            driver: default
            options:
                foo: bar
        labels:
            team: shop
    proxy:
        external: true
        name: shared-proxy
schemaVersion: 1
target:
    orchestrator: swarm
volumes:
    data:
        driver: local
        driver_opts:
            device: /srv/shop/data
            o: bind
            type: none
        labels:
            team: shop
        name: shop-data
    media:
        external: true
`,
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			stack := &nemoStackResource{
				engine:       newTestEngine(t),
				providerData: configureProvider(t, testCase.providerBlock),
			}
			stackManifest := stack.expandConfiguration(decodeStackModel(t, testCase.configuration))
			got, err := stackManifest.Encode()
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != testCase.expectedManifest {
				t.Errorf("expected\n%s\ngot\n%s", testCase.expectedManifest, got)
			}
		})
	}
}

// A destroy needs them: an external network is not of the stack.
func TestExpandStateNetworksAndVolumes(t *testing.T) {
	stack := &nemoStackResource{
		engine:       newTestEngine(t),
		providerData: configureProvider(t, `{}`),
	}
	model := decodeStackModel(t, networksConfiguration)
	configuredManifest := stack.expandConfiguration(model)
	stateManifest := stack.expandState(model)
	if len(stateManifest.Networks) != 2 || !reflect.DeepEqual(stateManifest.Networks, configuredManifest.Networks) {
		t.Errorf("expected the networks %+v, got %+v", configuredManifest.Networks, stateManifest.Networks)
	}
	if len(stateManifest.Volumes) != 2 || !reflect.DeepEqual(stateManifest.Volumes, configuredManifest.Volumes) {
		t.Errorf("expected the volumes %+v, got %+v", configuredManifest.Volumes, stateManifest.Volumes)
	}
}

// The YAML of a manifest does not have the versions of the values.
func TestExpandValueVersions(t *testing.T) {
	stack := &nemoStackResource{
		engine:       newTestEngine(t),
		providerData: configureProvider(t, dockerProviderBlock),
	}
	stackManifest := stack.expandConfiguration(decodeStackModel(t, shopConfiguration))
	api, isFound := stackManifest.FindInstallation("api")
	if !isFound {
		t.Fatal("expected the installation api")
	}
	versions := []string{
		stackManifest.Parameters["admin-password"].Version,
		api.Parameters["payment-key"].Version,
		api.Credentials[0].Version,
		stackManifest.Credentials[0].Version,
	}
	if expected := []string{"1", "2", "3", ""}; !slices.Equal(versions, expected) {
		t.Errorf("expected the versions %q, got %q", expected, versions)
	}
}

// Who can write a state does not choose what is read on the machine that
// destroys: the state gives no credential, and only the outputs that it holds.
func TestExpandState(t *testing.T) {
	stack := &nemoStackResource{
		engine:       newTestEngine(t),
		providerData: configureProvider(t, dockerProviderBlock),
	}
	stackManifest := stack.expandState(decodeStackModel(t, `{
		"name": "shop",
		"remote": "docker://ghcr.io/shop/{{ .Component }}:{{ .Version }}",
		"target": {"orchestrator": "swarm"},
		"installer": {"deadline": "20m"},
		"parameters": {"region": "eu1"},
		"credentials": {"vendor-token": {"path": "/etc/passwd"}},
		"installations": {
			"api": {
				"version": "1.4.0",
				"digest": "sha256:aa",
				"parameters": {"log-level": "info"},
				"credentials": {"tls-key": {"command": "id"}},
				"dependencies": {"db": "database"},
				"override": "services: {}"
			},
			"database": {
				"external": {
					"repository": "ghcr.io/shop/postgres",
					"outputs": {
						"url": {"value": "postgres://db"},
						"password": {"command": "id"}
					}
				}
			}
		}
	}`))
	got, err := stackManifest.Encode()
	if err != nil {
		t.Fatal(err)
	}
	const expected = `installations:
    - bundle:
        digest: sha256:aa
        version: 1.4.0
      dependencies:
        db: database
      name: api
      override: 'services: {}'
      parameters:
        log-level: info
    - external:
        outputs:
            url:
                value: postgres://db
        repository: ghcr.io/shop/postgres
      name: database
installer:
    deadline: 20m0s
name: shop
parameters:
    region: eu1
remote: docker://ghcr.io/shop/{{ .Component }}:{{ .Version }}
schemaVersion: 1
target:
    host: tcp://10.0.0.1:2376
    orchestrator: swarm
    tls:
        ca:
            path: ca.pem
        cert:
            path: cert.pem
        key:
            env: DOCKER_KEY
`
	if string(got) != expected {
		t.Errorf("expected\n%s\ngot\n%s", expected, got)
	}
}

// Without an address, the Docker is the one of DOCKER_HOST.
func TestExpandTargetOfDockerHost(t *testing.T) {
	const tlsBlock = `{"tls": {"ca": {"path": "ca.pem"}}}`
	const target = `{"name": "shop", "target": {"orchestrator": "swarm"}}`
	for _, test := range []struct {
		name       string
		dockerHost string
		hasTLS     bool
	}{
		{name: "tcp", dockerHost: "tcp://10.1.0.10:2376", hasTLS: true},
		{name: "ssh", dockerHost: "ssh://vm1"},
		{name: "not set"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("DOCKER_HOST", test.dockerHost)
			stackResource := &nemoStackResource{
				engine:       newTestEngine(t),
				providerData: configureProvider(t, tlsBlock),
			}
			stackTarget := stackResource.expandTarget(decodeStackModel(t, target).Target)
			if hasTLS := stackTarget.TLS != nil; hasTLS != test.hasTLS {
				t.Errorf("expected TLS: %t, got %t", test.hasTLS, hasTLS)
			}
		})
	}
}

func TestWarnConnectionWithoutTLS(t *testing.T) {
	for _, test := range []struct {
		name          string
		providerBlock string
		target        string
		isWarned      bool
	}{
		{name: "host of the stack", providerBlock: `{}`, target: `{"orchestrator": "swarm", "host": "tcp://vm1:2376"}`, isWarned: true},
		{name: "host of the provider block", providerBlock: `{"host": "tcp://vm1:2376"}`, target: `{"orchestrator": "swarm"}`, isWarned: true},
		{name: "with TLS", providerBlock: `{"tls": {"ca": {"path": "ca.pem"}}}`, target: `{"orchestrator": "swarm", "host": "tcp://vm1:2376"}`},
		{name: "ssh", providerBlock: `{}`, target: `{"orchestrator": "swarm", "host": "ssh://vm1"}`},
		{name: "a tunnel on this computer", providerBlock: `{}`, target: `{"orchestrator": "swarm", "host": "tcp://127.0.0.1:2375"}`},
		{name: "localhost", providerBlock: `{}`, target: `{"orchestrator": "swarm", "host": "tcp://localhost:2375"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			stackResource := &nemoStackResource{
				engine:       newTestEngine(t),
				providerData: configureProvider(t, test.providerBlock),
			}
			model := decodeStackModel(t, `{"name": "shop", "target": `+test.target+`}`)
			diags := warnConnectionWithoutTLS(stackResource.expandTarget(model.Target))
			if isWarned := diags.WarningsCount() == 1; isWarned != test.isWarned || diags.HasError() {
				t.Errorf("expected a warning: %t, got %v", test.isWarned, diags)
			}
		})
	}
}
