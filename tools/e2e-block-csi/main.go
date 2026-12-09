// Command csi-block is a minimal static block CSI driver for the e2e
// job. It serves a loop device on the kind node to pods that request a
// raw block volume. The e2e cluster cannot provision block volumes
// (local-path is Filesystem-only, and the in-tree hostPath plugin has
// no block mapper), and the pod template under test requires a bound
// Block PVC.
//
// The driver is deliberately tiny: one backing device, named in the PV
// volumeAttributes under "device". NodePublish bind-mounts it to the
// target device node. No snapshots, no expansion, no controller
// publish.
package main

import (
	"flag"
	"context"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"

	"google.golang.org/grpc"

	csi "github.com/container-storage-interface/spec/lib/go/csi"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type idServer struct {
	csi.UnimplementedIdentityServer
}

func (s *idServer) GetPluginInfo(_ context.Context, _ *csi.GetPluginInfoRequest) (*csi.GetPluginInfoResponse, error) {
	return &csi.GetPluginInfoResponse{
		Name:          "e2e-block",
		VendorVersion: "0.1.0",
	}, nil
}

func (s *idServer) GetPluginCapabilities(_ context.Context, _ *csi.GetPluginCapabilitiesRequest) (*csi.GetPluginCapabilitiesResponse, error) {
	// No controller: the PVs are static and local to the node.
	return &csi.GetPluginCapabilitiesResponse{}, nil
}

func (s *idServer) Probe(_ context.Context, _ *csi.ProbeRequest) (*csi.ProbeResponse, error) {
	return &csi.ProbeResponse{Ready: &wrapperspb.BoolValue{Value: true}}, nil
}

type nodeServer struct {
	csi.UnimplementedNodeServer
	nodeID string
}

func (s *nodeServer) NodeGetInfo(_ context.Context, _ *csi.NodeGetInfoRequest) (*csi.NodeGetInfoResponse, error) {
	return &csi.NodeGetInfoResponse{NodeId: s.nodeID}, nil
}

func (s *nodeServer) NodeGetCapabilities(_ context.Context, _ *csi.NodeGetCapabilitiesRequest) (*csi.NodeGetCapabilitiesResponse, error) {
	return &csi.NodeGetCapabilitiesResponse{Capabilities: []*csi.NodeServiceCapability{{
		Type: &csi.NodeServiceCapability_Rpc{Rpc: &csi.NodeServiceCapability_RPC{
			Type: csi.NodeServiceCapability_RPC_GET_VOLUME_STATS,
		}},
	}}}, nil
}

// NodePublish binds the backing device to the target path. For raw
// block volumes the target path is the device node the container sees;
// create it with the backing device's major/minors, then bind-mount.
func (s *nodeServer) NodePublishVolume(_ context.Context, req *csi.NodePublishVolumeRequest) (*csi.NodePublishVolumeResponse, error) {
	if req.VolumeCapability == nil || req.VolumeCapability.GetBlock() == nil {
		return nil, status.Error(codes.InvalidArgument, "only raw block volumes are supported")
	}
	dev := req.VolumeContext["device"]
	if dev == "" {
		return nil, status.Error(codes.InvalidArgument, "volumeAttributes[device] is required")
	}
	st, err := os.Stat(dev)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "backing device %s: %v", dev, err)
	}
	target := req.TargetPath
	if _, err := os.Lstat(target); os.IsNotExist(err) {
		if err := mknod(target, st); err != nil {
			return nil, status.Errorf(codes.Internal, "mknod %s: %v", target, err)
		}
	}
	if err := syscall.Mount(dev, target, "", uintptr(syscall.MS_BIND), ""); err != nil {
		return nil, status.Errorf(codes.Internal, "mount %s on %s: %v", dev, target, err)
	}
	return &csi.NodePublishVolumeResponse{}, nil
}

func (s *nodeServer) NodeUnpublishVolume(_ context.Context, req *csi.NodeUnpublishVolumeRequest) (*csi.NodeUnpublishVolumeResponse, error) {
	if err := syscall.Unmount(req.TargetPath, 0); err != nil {
		return nil, status.Errorf(codes.Internal, "umount %s: %v", req.TargetPath, err)
	}
	_ = os.Remove(req.TargetPath)
	return &csi.NodeUnpublishVolumeResponse{}, nil
}

// mknod recreates target as a device node with the major and minor
// numbers of src.
func mknod(target string, src os.FileInfo) error {
	stat, ok := src.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("unsupported file info")
	}
	return syscall.Mknod(target, 0660|syscall.S_IFBLK, int(stat.Rdev))
}

func main() {
	nodeID := flag.String("nodeid", "e2e-node", "node id reported to the kubelet")
	endpoint := flag.String("endpoint", "unix:///var/lib/csi/sockets/csi-e2e/csi.sock", "CSI socket endpoint")
	flag.Parse()

	addr, uerr := parseEndpoint(*endpoint)
	if uerr != nil {
		log.Fatal(uerr)
	}
	_ = os.Remove(addr)
	lis, err := net.Listen("unix", addr)
	if err != nil {
		log.Fatalf("listen %s: %v", addr, err)
	}
	srv := grpc.NewServer()
	csi.RegisterIdentityServer(srv, &idServer{})
	csi.RegisterNodeServer(srv, &nodeServer{nodeID: *nodeID})

	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGTERM)
		<-sig
		srv.GracefulStop()
	}()
	log.Printf("e2e-block csi listening on %s (node %s)", addr, *nodeID)
	if err := srv.Serve(lis); err != nil {
		log.Fatalf("serve: %v", err)
	}
}

func parseEndpoint(endpoint string) (string, error) {
	const unixPrefix = "unix://"
	if len(endpoint) < len(unixPrefix) || endpoint[:len(unixPrefix)] != unixPrefix {
		return "", fmt.Errorf("endpoint %q: only unix sockets are supported", endpoint)
	}
	return endpoint[len(unixPrefix):], nil
}
