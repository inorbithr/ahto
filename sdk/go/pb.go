// Package pb holds the code generated from proto/ and the descriptor set of the same
// files. Nothing here is written by hand except this file. Regenerate with
// `mise run proto`.
package pb

import (
	_ "embed"
	"fmt"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
)

// descriptorSet is the output of `buf build`: every file under proto/ahto with its
// imports and its comments. The comments become tool descriptions.
//
//go:embed descriptor.binpb
var descriptorSet []byte

// Files returns the descriptors of the protos compiled into ahto.
func Files() (*protoregistry.Files, error) {
	return ParseFiles(descriptorSet)
}

// ParseFiles reads a serialized FileDescriptorSet, such as the output of
// `buf build -o` or `protoc --include_imports --include_source_info -o`.
func ParseFiles(set []byte) (*protoregistry.Files, error) {
	var fds descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(set, &fds); err != nil {
		return nil, fmt.Errorf("pb: read descriptor set: %w", err)
	}
	files, err := protodesc.NewFiles(&fds)
	if err != nil {
		return nil, fmt.Errorf("pb: build descriptors: %w", err)
	}
	return files, nil
}
