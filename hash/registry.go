package hash

import (
	"sort"
	"sync"
)

type Hash struct {
	FileName string
	Hash     []byte
}

type Registry struct {
	mu     sync.Mutex
	hashes map[string][]byte
}

func NewRegistry() *Registry {
	return &Registry{
		hashes: map[string][]byte{},
	}
}

func (registry *Registry) Add(fileName string, hash []byte) {
	registry.mu.Lock()
	defer registry.mu.Unlock()

	registry.hashes[fileName] = hash
}

func (registry *Registry) Remove(fileName string) bool {
	registry.mu.Lock()
	defer registry.mu.Unlock()

	_, ok := registry.hashes[fileName]
	if ok {
		delete(registry.hashes, fileName)
	}

	return ok
}

func (registry *Registry) Hashes() []*Hash {
	registry.mu.Lock()
	defer registry.mu.Unlock()

	hashes := make([]*Hash, len(registry.hashes))

	var i int
	for k, v := range registry.hashes {
		hashes[i] = &Hash{
			FileName: k,
			Hash:     v,
		}
		i++
	}

	sort.Slice(hashes, func(i, j int) bool {
		return hashes[i].FileName < hashes[j].FileName
	})

	return hashes
}
