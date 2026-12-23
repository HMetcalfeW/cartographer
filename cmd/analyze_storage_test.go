package cmd

import "testing"

const (
	// storageYAML is a bound StatefulSet volume: the claim that the pods mount,
	// the volume it is bound to and the class of both.
	storageYAML = `
apiVersion: apps/v1
kind: StatefulSet
metadata: {name: db, namespace: shop}
spec:
  template:
    spec:
      volumes:
        - name: data
          persistentVolumeClaim: {claimName: data-db-0}
---
apiVersion: v1
kind: PersistentVolumeClaim
metadata: {name: data-db-0, namespace: shop}
spec: {volumeName: vol-0001, storageClassName: fast}
---
apiVersion: v1
kind: PersistentVolume
metadata: {name: vol-0001}
spec:
  storageClassName: fast
  claimRef: {namespace: shop, name: data-db-0}
---
apiVersion: storage.k8s.io/v1
kind: StorageClass
metadata: {name: fast}
`
)

func TestAnalyzeCommand_StorageChain(t *testing.T) {
	assertEveryFormat(t, storageYAML,
		resources{present: []string{
			"shop/StatefulSet/db", "shop/PersistentVolumeClaim/data-db-0",
			"PersistentVolume/vol-0001", "StorageClass/fast",
		}},
		resources{present: []string{
			"StatefulSet/db", "PersistentVolumeClaim/data-db-0",
			"PersistentVolume/vol-0001", "StorageClass/fast",
		}},
	)
}
