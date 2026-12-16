// go-ingest streams lines from standard input to a SignalCasket server.
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	signalcasketv1 "github.com/joet18/signalcasket/gen/go/signalcasket/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func main() {
	address := flag.String("addr", "localhost:50051", "SignalCasket gRPC address")
	sourceID := flag.String("source-id", "local-example", "stable identifier for this log producer")
	severity := flag.String("severity", "info", "event severity: trace, debug, info, warn, error, or fatal")
	service := flag.String("service", "", "logical service or component name")
	environment := flag.String("environment", "", "runtime environment")
	revision := flag.String("revision", "", "source-control revision")
	deploymentID := flag.String("deployment-id", "", "deployment identifier")
	flag.Parse()

	if err := ingest(*address, *sourceID, *severity, *service, *environment, *revision, *deploymentID, os.Stdin); err != nil {
		fmt.Fprintln(os.Stderr, "ingest logs:", err)
		os.Exit(1)
	}
}

func ingest(address, sourceID, severity, service, environment, revision, deploymentID string, input io.Reader) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	connection, err := grpc.NewClient(address, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return err
	}
	defer connection.Close()

	stream, err := signalcasketv1.NewTrailingServiceClient(connection).IngestLogs(ctx)
	if err != nil {
		return err
	}

	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), 256<<10)
	for scanner.Scan() {
		if err := stream.Send(&signalcasketv1.LogLine{
			Line:         scanner.Text(),
			Timestamp:    timestamppb.Now(),
			SourceId:     sourceID,
			Severity:     severity,
			Service:      service,
			Environment:  environment,
			Revision:     revision,
			DeploymentId: deploymentID,
		}); err != nil {
			return err
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}

	response, err := stream.CloseAndRecv()
	if err != nil {
		return err
	}
	fmt.Printf("success=%t lines_received=%d\n", response.GetSuccess(), response.GetLinesReceived())
	return nil
}
