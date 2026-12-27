package cluster

import (
	"cmp"
	"slices"

	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// loadedFiles are the kubeconfig files of loader, and those that the context in
// use names in raw, their merged content. client-go has resolved those against
// the folder of the kubeconfig that holds them. The context is the one called
// contextName, or the current one when that is empty.
func loadedFiles(loader clientcmd.ClientConfig, raw clientcmdapi.Config, contextName string) []string {
	files := loader.ConfigAccess().GetLoadingPrecedence()
	if current, ok := raw.Contexts[cmp.Or(contextName, raw.CurrentContext)]; ok {
		if server, ok := raw.Clusters[current.Cluster]; ok {
			files = append(files, server.CertificateAuthority)
		}
		if user, ok := raw.AuthInfos[current.AuthInfo]; ok {
			files = append(files, user.ClientCertificate, user.ClientKey, user.TokenFile)
		}
	}
	// An empty entry of $KUBECONFIG, or of a field, names no file.
	return slices.DeleteFunc(files, func(file string) bool { return file == "" })
}
