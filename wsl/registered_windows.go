package wsl

import "golang.org/x/sys/windows/registry"

// registered names the person's distributions, running or not. Reading them starts nothing, and without WSL there are
// none.
func registered() []string {
	const path = `Software\Microsoft\Windows\CurrentVersion\Lxss`
	root, err := registry.OpenKey(registry.CURRENT_USER, path, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return nil
	}
	defer func() { _ = root.Close() }()
	keys, _ := root.ReadSubKeyNames(-1)
	var names []string
	for _, key := range keys {
		distribution, err := registry.OpenKey(registry.CURRENT_USER, path+`\`+key, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		if name, _, err := distribution.GetStringValue("DistributionName"); err == nil {
			names = append(names, name)
		}
		_ = distribution.Close()
	}
	return names
}
