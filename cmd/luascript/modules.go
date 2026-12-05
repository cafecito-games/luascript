package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func validateModuleRoot(root string) (string, error) {
	cleanRoot := filepath.Clean(root)
	info, err := os.Stat(cleanRoot)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("module root %q is not a directory", root)
	}
	return cleanRoot, nil
}

func validateModuleName(name string) ([]string, error) {
	if name == "" {
		return nil, errors.New("module name must not be empty")
	}
	if strings.ContainsAny(name, "/\\\x00") {
		return nil, fmt.Errorf("invalid module name %q: path separators and null bytes are not allowed", name)
	}
	if strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".") || strings.Contains(name, "..") {
		return nil, fmt.Errorf("invalid module name %q: invalid dot placement", name)
	}
	segments := strings.Split(name, ".")
	for _, segment := range segments {
		if segment == "" || segment == "." || segment == ".." {
			return nil, fmt.Errorf("invalid module name %q: invalid path segment", name)
		}
	}
	return segments, nil
}

type dirModuleResolver struct {
	cleanRoot      string
	compileOptions luascript.CompileOptions
	cache          map[string]*luascript.Chunk
}

func newDirModuleResolver(root string, compileOptions luascript.CompileOptions) (*dirModuleResolver, error) {
	cleanRoot, err := validateModuleRoot(root)
	if err != nil {
		return nil, err
	}
	return &dirModuleResolver{
		cleanRoot:      cleanRoot,
		compileOptions: compileOptions,
		cache:          make(map[string]*luascript.Chunk),
	}, nil
}

func (resolver *dirModuleResolver) load(name string) (*luascript.Chunk, error) {
	segments, err := validateModuleName(name)
	if err != nil {
		return nil, err
	}
	if cached, ok := resolver.cache[name]; ok {
		return cached, nil
	}

	parts := make([]string, 0, len(segments)+1)
	parts = append(parts, resolver.cleanRoot)
	parts = append(parts, segments...)
	target := filepath.Join(parts...) + ".lua"

	rel, err := filepath.Rel(resolver.cleanRoot, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("invalid module name %q: escapes module root", name)
	}

	limit := resolver.compileOptions.MaxSourceBytes
	if limit == 0 {
		limit = luascript.DefaultMaxSourceBytes
	}
	file, err := os.Open(target)
	if err != nil {
		return nil, err
	}
	source, readErr := readSource(file, limit)
	_ = file.Close()
	if readErr != nil {
		return nil, readErr
	}

	chunk, err := luascript.Compile(target, source, resolver.compileOptions)
	if err != nil {
		return nil, err
	}
	resolver.cache[name] = chunk
	return chunk, nil
}

func checkModuleRoot(root string, compileOptions luascript.CompileOptions) (code, filePath string, err error) {
	cleanRoot, err := validateModuleRoot(root)
	if err != nil {
		return "read_source", root, err
	}
	limit := compileOptions.MaxSourceBytes
	if limit == 0 {
		limit = luascript.DefaultMaxSourceBytes
	}

	walkErr := filepath.WalkDir(cleanRoot, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			code = "read_source"
			filePath = path
			return walkErr
		}
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".lua") {
			return nil
		}
		file, openErr := os.Open(path)
		if openErr != nil {
			code = "read_source"
			filePath = path
			return openErr
		}
		source, readErr := readSource(file, limit)
		_ = file.Close()
		if readErr != nil {
			code = "read_source"
			filePath = path
			return readErr
		}
		if _, compileErr := luascript.Compile(path, source, compileOptions); compileErr != nil {
			code = "compile_error"
			filePath = path
			return compileErr
		}
		return nil
	})
	if walkErr != nil {
		return code, filePath, walkErr
	}
	return "", "", nil
}
