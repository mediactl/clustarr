# cert-manager CustomResourceDefinitions

`v1.21.3/certificate.yaml.gz`, `v1.21.3/issuer.yaml.gz` and
`v1.21.3/certificaterequest.yaml.gz` are the `Certificate`, `Issuer` and
`CertificateRequest` CustomResourceDefinitions of cert-manager v1.21.3,
each cut unchanged from that release's `cert-manager.crds.yaml`
(<https://github.com/cert-manager/cert-manager/releases/download/v1.21.3/cert-manager.crds.yaml>,
Apache-2.0) and gzipped (`gzip -9 -n`): the Issuer's is 325 kB plain.

`test/installtest.CertManagerCRDs` installs them in an envtest apiserver, so
the Issuers and Certificates `manager postgres declare` applies
(`pkg/postgres/cnpg/certificates.go`) are held to cert-manager's own schema.
cert-manager is not a dependency of the chart, so there is no vendored chart
to take them from, as there is for CloudNativePG and External Secrets.

To move to another release: download its `cert-manager.crds.yaml`, cut the three
documents out, gzip them into a directory named for the version, and change
`certManagerVersion` in `test/installtest/certmanager.go`.
