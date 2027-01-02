package metadata

import (
	"context"
	"fmt"
	"math/big"
	"slices"
	"testing"

	"github.com/forbole/juno/v4/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/modular/metadata/types"
	"github.com/mocachain/moca-storage-provider/store/bsdb"
	sptypes "github.com/mocachain/moca/v2/x/sp/types"
)

func TestMetadataModularGfSpListVirtualGroupFamiliesBySpID_Success(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().ListVirtualGroupFamiliesBySpID(gomock.Any()).DoAndReturn(
		func(uint32) ([]*bsdb.GlobalVirtualGroupFamily, error) {
			return []*bsdb.GlobalVirtualGroupFamily{
				&bsdb.GlobalVirtualGroupFamily{
					ID:                         1,
					GlobalVirtualGroupFamilyId: 1,
					PrimarySpId:                1,
					GlobalVirtualGroupIds:      []uint32{1},
					VirtualPaymentAddress:      common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
					CreateAt:                   0,
					CreateTxHash:               common.HexToHash("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
					CreateTime:                 0,
					UpdateAt:                   0,
					UpdateTxHash:               common.HexToHash("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
					UpdateTime:                 0,
					Removed:                    false,
				},
			}, nil
		},
	).Times(1)
	vgf, err := a.GfSpListVirtualGroupFamiliesBySpID(context.Background(), &types.GfSpListVirtualGroupFamiliesBySpIDRequest{
		SpId: 1,
	})
	assert.Nil(t, err)
	assert.Equal(t, []uint32{1}, vgf.GlobalVirtualGroupFamilies[0].GlobalVirtualGroupIds)
}

func TestMetadataModularGfSpListVirtualGroupFamiliesBySpID_Fail(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().ListVirtualGroupFamiliesBySpID(gomock.Any()).DoAndReturn(
		func(uint32) ([]*bsdb.GlobalVirtualGroupFamily, error) {
			return nil, ErrExceedRequest
		},
	).Times(1)
	_, err := a.GfSpListVirtualGroupFamiliesBySpID(context.Background(), &types.GfSpListVirtualGroupFamiliesBySpIDRequest{
		SpId: 1,
	})
	assert.NotNil(t, err)
}

func TestMetadataModularGfSpGetGlobalVirtualGroupByGvgID_Success(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().GetGlobalVirtualGroupByGvgID(gomock.Any()).DoAndReturn(
		func(uint32) (*bsdb.GlobalVirtualGroup, error) {
			return &bsdb.GlobalVirtualGroup{
				ID:                    1,
				GlobalVirtualGroupId:  1,
				FamilyId:              1,
				PrimarySpId:           1,
				SecondarySpIds:        []uint32{1},
				StoredSize:            1,
				VirtualPaymentAddress: common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
				TotalDeposit:          nil,
				CreateAt:              0,
				CreateTxHash:          common.HexToHash("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
				CreateTime:            0,
				UpdateAt:              0,
				UpdateTxHash:          common.HexToHash("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
				UpdateTime:            0,
				Removed:               false,
			}, nil
		},
	).Times(1)
	gvg, err := a.GfSpGetGlobalVirtualGroupByGvgID(context.Background(), &types.GfSpGetGlobalVirtualGroupByGvgIDRequest{
		GvgId: 1,
	})
	assert.Nil(t, err)
	assert.Equal(t, uint32(1), gvg.GlobalVirtualGroup.FamilyId)
}

func TestMetadataModularGfSpGetGlobalVirtualGroupByGvgID_Fail(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().GetGlobalVirtualGroupByGvgID(gomock.Any()).DoAndReturn(
		func(uint32) (*bsdb.GlobalVirtualGroup, error) {
			return nil, ErrDanglingPointer
		},
	).Times(1)
	_, err := a.GfSpGetGlobalVirtualGroupByGvgID(context.Background(), &types.GfSpGetGlobalVirtualGroupByGvgIDRequest{
		GvgId: 1,
	})
	assert.NotNil(t, err)
}

func TestMetadataModularGfSpGetVirtualGroupFamily_Success(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().GetVirtualGroupFamiliesByVgfID(gomock.Any()).DoAndReturn(
		func(uint32) (*bsdb.GlobalVirtualGroupFamily, error) {
			return &bsdb.GlobalVirtualGroupFamily{
				ID:                         1,
				GlobalVirtualGroupFamilyId: 1,
				PrimarySpId:                1,
				GlobalVirtualGroupIds:      []uint32{1},
				VirtualPaymentAddress:      common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
				CreateAt:                   0,
				CreateTxHash:               common.HexToHash("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
				CreateTime:                 0,
				UpdateAt:                   0,
				UpdateTxHash:               common.HexToHash("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
				UpdateTime:                 0,
				Removed:                    false,
			}, nil
		},
	).Times(1)
	vgf, err := a.GfSpGetVirtualGroupFamily(context.Background(), &types.GfSpGetVirtualGroupFamilyRequest{
		VgfId: 1,
	})
	assert.Nil(t, err)
	assert.Equal(t, uint32(1), vgf.Vgf.Id)
}

func TestMetadataModularGfSpGetVirtualGroupFamily_Fail(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().GetVirtualGroupFamiliesByVgfID(gomock.Any()).DoAndReturn(
		func(uint32) (*bsdb.GlobalVirtualGroupFamily, error) {
			return nil, ErrDanglingPointer
		},
	).Times(1)
	_, err := a.GfSpGetVirtualGroupFamily(context.Background(), &types.GfSpGetVirtualGroupFamilyRequest{
		VgfId: 1,
	})
	assert.NotNil(t, err)
}

func TestMetadataModularGfSpGetGlobalVirtualGroup_Success(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().GetGvgByBucketAndLvgID(gomock.Any(), gomock.Any()).DoAndReturn(
		func(common.Hash, uint32) (*bsdb.GlobalVirtualGroup, error) {
			return &bsdb.GlobalVirtualGroup{
				ID:                    1,
				GlobalVirtualGroupId:  1,
				FamilyId:              1,
				PrimarySpId:           1,
				SecondarySpIds:        []uint32{1},
				StoredSize:            1,
				VirtualPaymentAddress: common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
				TotalDeposit:          nil,
				CreateAt:              0,
				CreateTxHash:          common.HexToHash("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
				CreateTime:            0,
				UpdateAt:              0,
				UpdateTxHash:          common.HexToHash("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
				UpdateTime:            0,
				Removed:               false,
			}, nil
		},
	).Times(1)
	gvg, err := a.GfSpGetGlobalVirtualGroup(context.Background(), &types.GfSpGetGlobalVirtualGroupRequest{
		BucketId: 1,
		LvgId:    1,
	})
	assert.Nil(t, err)
	assert.Equal(t, uint32(1), gvg.Gvg.Id)
}

func TestMetadataModularGfSpGetGlobalVirtualGroup_Fail(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().GetGvgByBucketAndLvgID(gomock.Any(), gomock.Any()).DoAndReturn(
		func(common.Hash, uint32) (*bsdb.GlobalVirtualGroup, error) {
			return nil, ErrExceedRequest
		},
	).Times(1)
	_, err := a.GfSpGetGlobalVirtualGroup(context.Background(), &types.GfSpGetGlobalVirtualGroupRequest{
		BucketId: 1,
		LvgId:    1,
	})
	assert.NotNil(t, err)
}

func TestMetadataModularGfSpListMigrateBucketEvents_Success(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().GetLatestBlockNumber().DoAndReturn(
		func() (uint64, error) {
			return 100000, nil
		},
	).Times(1)
	m.EXPECT().ListMigrateBucketEvents(gomock.Any(), gomock.Any()).DoAndReturn(
		func(spID uint32, filters ...func(*gorm.DB) *gorm.DB) ([]*bsdb.EventMigrationBucket, []*bsdb.EventCompleteMigrationBucket, []*bsdb.EventCancelMigrationBucket, []*bsdb.EventRejectMigrateBucket, error) {
			return []*bsdb.EventMigrationBucket{
					&bsdb.EventMigrationBucket{
						ID:             1,
						BucketID:       common.HexToHash("1"),
						Operator:       common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
						BucketName:     "",
						DstPrimarySpId: 1,
						CreateAt:       0,
						CreateTxHash:   common.HexToHash("1"),
						CreateTime:     0,
					},
				},
				[]*bsdb.EventCompleteMigrationBucket{
					&bsdb.EventCompleteMigrationBucket{
						ID:                         0,
						BucketID:                   common.HexToHash("1"),
						Operator:                   common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
						BucketName:                 "",
						GlobalVirtualGroupFamilyId: 0,
						SrcPrimarySpId:             1,
						CreateAt:                   1,
						CreateTxHash:               common.HexToHash("1"),
						CreateTime:                 1,
					},
				},
				[]*bsdb.EventCancelMigrationBucket{
					&bsdb.EventCancelMigrationBucket{
						ID:           0,
						BucketID:     common.HexToHash("1"),
						Operator:     common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
						BucketName:   "",
						CreateAt:     1,
						CreateTxHash: common.HexToHash("1"),
						CreateTime:   1,
					},
				},
				[]*bsdb.EventRejectMigrateBucket{
					&bsdb.EventRejectMigrateBucket{
						ID:           0,
						BucketID:     common.HexToHash("1"),
						Operator:     common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
						BucketName:   "",
						CreateAt:     1,
						CreateTxHash: common.HexToHash("1"),
						CreateTime:   1,
					},
				}, nil
		},
	).Times(1)
	chain := consensus.NewMockConsensus(ctrl)
	a.baseApp.SetConsensus(chain)
	chain.EXPECT().QuerySPByID(gomock.Any(), uint32(1)).Return(&sptypes.StorageProvider{OperatorAddress: "0x11E0A11A7A01E2E757447B52FBD7152004AC699D"}, nil).Times(2)
	res, err := a.GfSpListMigrateBucketEvents(context.Background(), &types.GfSpListMigrateBucketEventsRequest{
		BlockId: 999,
		SpId:    1,
	})
	assert.Nil(t, err)
	assert.Equal(t, 0, len(res.Events))
}

func TestMetadataModularGfSpListMigrateBucketEvents_Success2(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().GetLatestBlockNumber().DoAndReturn(
		func() (uint64, error) {
			return 100000, nil
		},
	).Times(1)
	m.EXPECT().ListMigrateBucketEvents(gomock.Any(), gomock.Any()).DoAndReturn(
		func(spID uint32, filters ...func(*gorm.DB) *gorm.DB) ([]*bsdb.EventMigrationBucket, []*bsdb.EventCompleteMigrationBucket, []*bsdb.EventCancelMigrationBucket, []*bsdb.EventRejectMigrateBucket, error) {
			return []*bsdb.EventMigrationBucket{
					&bsdb.EventMigrationBucket{
						ID:             1,
						BucketID:       common.HexToHash("1"),
						Operator:       common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
						BucketName:     "",
						DstPrimarySpId: 1,
						CreateAt:       0,
						CreateTxHash:   common.HexToHash("1"),
						CreateTime:     0,
					},
				}, nil,
				[]*bsdb.EventCancelMigrationBucket{
					&bsdb.EventCancelMigrationBucket{
						ID:           0,
						BucketID:     common.HexToHash("1"),
						Operator:     common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
						BucketName:   "",
						CreateAt:     1,
						CreateTxHash: common.HexToHash("1"),
						CreateTime:   1,
					},
				},
				[]*bsdb.EventRejectMigrateBucket{
					&bsdb.EventRejectMigrateBucket{
						ID:           0,
						BucketID:     common.HexToHash("1"),
						Operator:     common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
						BucketName:   "",
						CreateAt:     1,
						CreateTxHash: common.HexToHash("1"),
						CreateTime:   1,
					},
				}, nil
		},
	).Times(1)
	res, err := a.GfSpListMigrateBucketEvents(context.Background(), &types.GfSpListMigrateBucketEventsRequest{
		BlockId: 999,
		SpId:    1,
	})
	assert.Nil(t, err)
	assert.Equal(t, 1, len(res.Events))
}

func TestMetadataModularGfSpListMigrateBucketEvents_Fail(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().GetLatestBlockNumber().DoAndReturn(
		func() (uint64, error) {
			return 100000, nil
		},
	).Times(1)
	m.EXPECT().ListMigrateBucketEvents(gomock.Any(), gomock.Any()).DoAndReturn(
		func(spID uint32, filters ...func(*gorm.DB) *gorm.DB) ([]*bsdb.EventMigrationBucket, []*bsdb.EventCompleteMigrationBucket, []*bsdb.EventCancelMigrationBucket, []*bsdb.EventRejectMigrateBucket, error) {
			return nil, nil, nil, nil, ErrExceedRequest
		},
	).Times(1)
	_, err := a.GfSpListMigrateBucketEvents(context.Background(), &types.GfSpListMigrateBucketEventsRequest{
		BlockId: 999,
		SpId:    1,
	})
	assert.NotNil(t, err)
}

func TestMetadataModularGfSpListMigrateBucketEvents_Fail2(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().GetLatestBlockNumber().DoAndReturn(
		func() (uint64, error) {
			return 100000, nil
		},
	).Times(1)
	_, err := a.GfSpListMigrateBucketEvents(context.Background(), &types.GfSpListMigrateBucketEventsRequest{
		BlockId: 1000001,
		SpId:    1,
	})
	assert.NotNil(t, err)
}

func TestMetadataModularGfSpListMigrateBucketEvents_Fail3(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().GetLatestBlockNumber().DoAndReturn(
		func() (uint64, error) {
			return 0, ErrExceedRequest
		},
	).Times(1)
	_, err := a.GfSpListMigrateBucketEvents(context.Background(), &types.GfSpListMigrateBucketEventsRequest{
		BlockId: 1000001,
		SpId:    1,
	})
	assert.NotNil(t, err)
}

func TestMetadataModularGfSpGetSPMigratingBucketNumber_Success(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().ListMigrateBucketEvents(gomock.Any(), gomock.Any()).DoAndReturn(
		func(spID uint32, filters ...func(*gorm.DB) *gorm.DB) ([]*bsdb.EventMigrationBucket, []*bsdb.EventCompleteMigrationBucket, []*bsdb.EventCancelMigrationBucket, []*bsdb.EventRejectMigrateBucket, error) {
			return []*bsdb.EventMigrationBucket{
					&bsdb.EventMigrationBucket{
						ID:             1,
						BucketID:       common.HexToHash("1"),
						Operator:       common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
						BucketName:     "",
						DstPrimarySpId: 1,
						CreateAt:       0,
						CreateTxHash:   common.HexToHash("1"),
						CreateTime:     0,
					},
				},
				[]*bsdb.EventCompleteMigrationBucket{
					&bsdb.EventCompleteMigrationBucket{
						ID:                         0,
						BucketID:                   common.HexToHash("1"),
						Operator:                   common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
						BucketName:                 "",
						GlobalVirtualGroupFamilyId: 0,
						SrcPrimarySpId:             1,
						CreateAt:                   2,
						CreateTxHash:               common.HexToHash("1"),
						CreateTime:                 2,
					},
				},
				[]*bsdb.EventCancelMigrationBucket{
					&bsdb.EventCancelMigrationBucket{
						ID:           0,
						BucketID:     common.HexToHash("1"),
						Operator:     common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
						BucketName:   "",
						CreateAt:     1,
						CreateTxHash: common.HexToHash("1"),
						CreateTime:   1,
					},
				},
				[]*bsdb.EventRejectMigrateBucket{
					&bsdb.EventRejectMigrateBucket{
						ID:           0,
						BucketID:     common.HexToHash("1"),
						Operator:     common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
						BucketName:   "",
						CreateAt:     1,
						CreateTxHash: common.HexToHash("1"),
						CreateTime:   1,
					},
				}, nil
		},
	).Times(1)
	count, err := a.GfSpGetSPMigratingBucketNumber(context.Background(), &types.GfSpGetSPMigratingBucketNumberRequest{
		SpId: 1,
	})
	assert.Nil(t, err)
	assert.Equal(t, uint64(0), count.Count)
}

func TestMetadataModularGfSpGetSPMigratingBucketNumber_Success2(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().ListMigrateBucketEvents(gomock.Any(), gomock.Any()).DoAndReturn(
		func(spID uint32, filters ...func(*gorm.DB) *gorm.DB) ([]*bsdb.EventMigrationBucket, []*bsdb.EventCompleteMigrationBucket, []*bsdb.EventCancelMigrationBucket, []*bsdb.EventRejectMigrateBucket, error) {
			return []*bsdb.EventMigrationBucket{
					&bsdb.EventMigrationBucket{
						ID:             1,
						BucketID:       common.HexToHash("1"),
						Operator:       common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
						BucketName:     "",
						DstPrimarySpId: 1,
						CreateAt:       0,
						CreateTxHash:   common.HexToHash("1"),
						CreateTime:     0,
					},
				}, nil,
				[]*bsdb.EventCancelMigrationBucket{
					&bsdb.EventCancelMigrationBucket{
						ID:           0,
						BucketID:     common.HexToHash("1"),
						Operator:     common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
						BucketName:   "",
						CreateAt:     1,
						CreateTxHash: common.HexToHash("1"),
						CreateTime:   1,
					},
				},
				[]*bsdb.EventRejectMigrateBucket{
					&bsdb.EventRejectMigrateBucket{
						ID:           0,
						BucketID:     common.HexToHash("1"),
						Operator:     common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
						BucketName:   "",
						CreateAt:     1,
						CreateTxHash: common.HexToHash("1"),
						CreateTime:   1,
					},
				}, nil
		},
	).Times(1)
	count, err := a.GfSpGetSPMigratingBucketNumber(context.Background(), &types.GfSpGetSPMigratingBucketNumberRequest{
		SpId: 1,
	})
	assert.Nil(t, err)
	assert.Equal(t, uint64(0), count.Count)
}

func TestMetadataModularGfSpGetSPMigratingBucketNumber_Success3(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().ListMigrateBucketEvents(gomock.Any(), gomock.Any()).DoAndReturn(
		func(spID uint32, filters ...func(*gorm.DB) *gorm.DB) ([]*bsdb.EventMigrationBucket, []*bsdb.EventCompleteMigrationBucket, []*bsdb.EventCancelMigrationBucket, []*bsdb.EventRejectMigrateBucket, error) {
			return []*bsdb.EventMigrationBucket{
				&bsdb.EventMigrationBucket{
					ID:             1,
					BucketID:       common.HexToHash("1"),
					Operator:       common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
					BucketName:     "",
					DstPrimarySpId: 1,
					CreateAt:       0,
					CreateTxHash:   common.HexToHash("1"),
					CreateTime:     0,
				},
			}, nil, nil, nil, nil
		},
	).Times(1)
	count, err := a.GfSpGetSPMigratingBucketNumber(context.Background(), &types.GfSpGetSPMigratingBucketNumberRequest{
		SpId: 1,
	})
	assert.Nil(t, err)
	assert.Equal(t, uint64(1), count.Count)
}

func TestMetadataModularGfSpGetSPMigratingBucketNumber_Fail(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().ListMigrateBucketEvents(gomock.Any(), gomock.Any()).DoAndReturn(
		func(spID uint32, filters ...func(*gorm.DB) *gorm.DB) ([]*bsdb.EventMigrationBucket, []*bsdb.EventCompleteMigrationBucket, []*bsdb.EventCancelMigrationBucket, []*bsdb.EventRejectMigrateBucket, error) {
			return nil, nil, nil, nil, ErrExceedRequest
		},
	).Times(1)
	_, err := a.GfSpGetSPMigratingBucketNumber(context.Background(), &types.GfSpGetSPMigratingBucketNumberRequest{
		SpId: 1,
	})
	assert.NotNil(t, err)
}

// A family and a GVG with the same number have a swap out each.
func TestMetadataModularGfSpListSwapOutEvents_FamilyAndGVGWithOneNumber(t *testing.T) {
	a := setup(t)
	m := bsdb.NewMockBSDB(gomock.NewController(t))
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().GetLatestBlockNumber().Return(uint64(100), nil).Times(2)
	family := &bsdb.EventSwapOut{StorageProviderId: 2, GlobalVirtualGroupFamilyId: 9, SuccessorSpId: 1, CreateAt: 10}
	gvg := &bsdb.EventSwapOut{StorageProviderId: 2, GlobalVirtualGroupIds: []uint32{9}, SuccessorSpId: 3, CreateAt: 10}

	list := func(completed []*bsdb.EventCompleteSwapOut, cancelled []*bsdb.EventCancelSwapOut) (ofFamily, ofGVG *types.ListSwapOutEvents) {
		m.EXPECT().ListSwapOutEvents(uint64(100), uint32(2)).Return([]*bsdb.EventSwapOut{family, gvg}, completed, cancelled, nil)
		resp, err := a.GfSpListSwapOutEvents(context.Background(), &types.GfSpListSwapOutEventsRequest{SpId: 2, BlockId: 100})
		require.NoError(t, err)
		require.Len(t, resp.Events, 2)
		ofFamily, ofGVG = resp.Events[0], resp.Events[1]
		if ofFamily.Events.GlobalVirtualGroupFamilyId == 0 {
			ofFamily, ofGVG = ofGVG, ofFamily
		}
		require.Equal(t, uint32(1), ofFamily.Events.SuccessorSpId)
		require.Equal(t, uint32(3), ofGVG.Events.SuccessorSpId)
		return ofFamily, ofGVG
	}

	ofFamily, ofGVG := list([]*bsdb.EventCompleteSwapOut{
		{StorageProviderId: 3, SrcStorageProviderId: 2, GlobalVirtualGroupIds: []uint32{9}, CreateAt: 20},
	}, nil)
	require.Nil(t, ofFamily.CompleteEvents)
	require.NotNil(t, ofGVG.CompleteEvents)

	ofFamily, ofGVG = list(nil, []*bsdb.EventCancelSwapOut{
		{StorageProviderId: 2, GlobalVirtualGroupFamilyId: 9, SuccessorSpId: 1, CreateAt: 20},
	})
	require.NotNil(t, ofFamily.CancelEvents)
	require.Nil(t, ofGVG.CancelEvents)
}

func TestMetadataModularGfSpListSwapOutEvents_Success(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().GetLatestBlockNumber().DoAndReturn(
		func() (uint64, error) {
			return 100000, nil
		},
	).Times(1)
	m.EXPECT().ListSwapOutEvents(gomock.Any(), gomock.Any()).DoAndReturn(
		func(blockID uint64, spID uint32) ([]*bsdb.EventSwapOut, []*bsdb.EventCompleteSwapOut, []*bsdb.EventCancelSwapOut, error) {
			return []*bsdb.EventSwapOut{
					&bsdb.EventSwapOut{
						ID:                         1,
						StorageProviderId:          1,
						GlobalVirtualGroupFamilyId: 1,
						GlobalVirtualGroupIds:      []uint32{1},
						SuccessorSpId:              1,
						CreateAt:                   1,
						CreateTxHash:               common.HexToHash("1"),
						CreateTime:                 0,
					},
				},
				[]*bsdb.EventCompleteSwapOut{
					&bsdb.EventCompleteSwapOut{
						ID:                         1,
						StorageProviderId:          1,
						SrcStorageProviderId:       1,
						GlobalVirtualGroupFamilyId: 1,
						GlobalVirtualGroupIds:      []uint32{1},
						CreateAt:                   3,
						CreateTxHash:               common.HexToHash("1"),
						CreateTime:                 3,
					},
				},
				[]*bsdb.EventCancelSwapOut{
					&bsdb.EventCancelSwapOut{
						ID:                         1,
						StorageProviderId:          1,
						SuccessorSpId:              1,
						GlobalVirtualGroupFamilyId: 1,
						GlobalVirtualGroupIds:      []uint32{1},
						CreateAt:                   2,
						CreateTxHash:               common.HexToHash("1"),
						CreateTime:                 2,
					},
				}, nil
		},
	).Times(1)
	res, err := a.GfSpListSwapOutEvents(context.Background(), &types.GfSpListSwapOutEventsRequest{
		BlockId: 999,
		SpId:    1,
	})
	assert.Nil(t, err)
	assert.Equal(t, 1, len(res.Events))
}

// The events are listed up to the latest block. A cancelled swap out is listed as such, also if the same family
// was swapped out and completed before.
func TestMetadataModularGfSpListSwapOutEvents_UntilLatest(t *testing.T) {
	a := setup(t)
	m := bsdb.NewMockBSDB(gomock.NewController(t))
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().GetLatestBlockNumber().Return(uint64(100), nil)
	m.EXPECT().ListSwapOutEvents(uint64(100), uint32(1)).Return(
		[]*bsdb.EventSwapOut{
			{StorageProviderId: 1, GlobalVirtualGroupFamilyId: 7, SuccessorSpId: 2, CreateAt: 1},
			{StorageProviderId: 1, GlobalVirtualGroupFamilyId: 7, SuccessorSpId: 3, CreateAt: 5},
		},
		[]*bsdb.EventCompleteSwapOut{{StorageProviderId: 2, SrcStorageProviderId: 1, GlobalVirtualGroupFamilyId: 7, CreateAt: 2}},
		[]*bsdb.EventCancelSwapOut{{StorageProviderId: 1, GlobalVirtualGroupFamilyId: 7, SuccessorSpId: 3, CreateAt: 6}}, nil)

	res, err := a.GfSpListSwapOutEvents(context.Background(), &types.GfSpListSwapOutEventsRequest{SpId: 1, UntilLatest: true})
	assert.NoError(t, err)
	assert.Len(t, res.GetEvents(), 1)
	assert.Equal(t, uint32(3), res.GetEvents()[0].GetEvents().GetSuccessorSpId())
	assert.Nil(t, res.GetEvents()[0].GetCompleteEvents())
	assert.NotNil(t, res.GetEvents()[0].GetCancelEvents())
}

// A slot that is cancelled and swapped out to another sp in one block is listed as open.
func TestMetadataModularGfSpListSwapOutEvents_CancelledAndSentInOneBlock(t *testing.T) {
	a := setup(t)
	m := bsdb.NewMockBSDB(gomock.NewController(t))
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().GetLatestBlockNumber().Return(uint64(100), nil)
	m.EXPECT().ListSwapOutEvents(uint64(100), uint32(1)).Return(
		[]*bsdb.EventSwapOut{
			{StorageProviderId: 1, GlobalVirtualGroupFamilyId: 7, SuccessorSpId: 2, CreateAt: 5},
			{StorageProviderId: 1, GlobalVirtualGroupFamilyId: 7, SuccessorSpId: 3, CreateAt: 6},
			{StorageProviderId: 1, GlobalVirtualGroupFamilyId: 8, SuccessorSpId: 2, CreateAt: 6},
		}, nil,
		[]*bsdb.EventCancelSwapOut{
			{StorageProviderId: 1, GlobalVirtualGroupFamilyId: 7, SuccessorSpId: 2, CreateAt: 6},
			{StorageProviderId: 1, GlobalVirtualGroupFamilyId: 8, SuccessorSpId: 2, CreateAt: 6},
		}, nil)

	res, err := a.GfSpListSwapOutEvents(t.Context(), &types.GfSpListSwapOutEventsRequest{SpId: 1, UntilLatest: true})
	assert.NoError(t, err)
	assert.Len(t, res.GetEvents(), 2)
	for _, listed := range res.GetEvents() {
		assert.Nil(t, listed.GetCompleteEvents())
		if listed.GetEvents().GetGlobalVirtualGroupFamilyId() == 8 {
			assert.NotNil(t, listed.GetCancelEvents(), "cancelled in the block that it was sent in")
			continue
		}
		assert.Equal(t, uint32(3), listed.GetEvents().GetSuccessorSpId())
		assert.Nil(t, listed.GetCancelEvents())
	}
}

func TestMetadataModularGfSpGfSpListSwapOutEvents_Success2(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().GetLatestBlockNumber().DoAndReturn(
		func() (uint64, error) {
			return 100000, nil
		},
	).Times(1)
	m.EXPECT().ListSwapOutEvents(gomock.Any(), gomock.Any()).DoAndReturn(
		func(blockID uint64, spID uint32) ([]*bsdb.EventSwapOut, []*bsdb.EventCompleteSwapOut, []*bsdb.EventCancelSwapOut, error) {
			return []*bsdb.EventSwapOut{
					&bsdb.EventSwapOut{
						ID:                         1,
						StorageProviderId:          1,
						GlobalVirtualGroupFamilyId: 1,
						GlobalVirtualGroupIds:      []uint32{1},
						SuccessorSpId:              1,
						CreateAt:                   1,
						CreateTxHash:               common.HexToHash("1"),
						CreateTime:                 0,
					},
				}, nil,
				[]*bsdb.EventCancelSwapOut{
					&bsdb.EventCancelSwapOut{
						ID:                         1,
						StorageProviderId:          1,
						SuccessorSpId:              1,
						GlobalVirtualGroupFamilyId: 1,
						GlobalVirtualGroupIds:      []uint32{1},
						CreateAt:                   2,
						CreateTxHash:               common.HexToHash("1"),
						CreateTime:                 2,
					},
				}, nil
		},
	).Times(1)
	res, err := a.GfSpListSwapOutEvents(context.Background(), &types.GfSpListSwapOutEventsRequest{
		BlockId: 999,
		SpId:    1,
	})
	assert.Nil(t, err)
	assert.Equal(t, 1, len(res.Events))
}

func TestMetadataModularGfSpGfSpListSwapOutEvents_Fail(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().GetLatestBlockNumber().DoAndReturn(
		func() (uint64, error) {
			return 100000, nil
		},
	).Times(1)
	m.EXPECT().ListSwapOutEvents(gomock.Any(), gomock.Any()).DoAndReturn(
		func(blockID uint64, spID uint32) ([]*bsdb.EventSwapOut, []*bsdb.EventCompleteSwapOut, []*bsdb.EventCancelSwapOut, error) {
			return nil, nil, nil, ErrExceedRequest
		},
	).Times(1)
	_, err := a.GfSpListSwapOutEvents(context.Background(), &types.GfSpListSwapOutEventsRequest{
		BlockId: 999,
		SpId:    1,
	})

	assert.NotNil(t, err)
}

func TestMetadataModularGfSpGfSpListSwapOutEvents_Fail2(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().GetLatestBlockNumber().DoAndReturn(
		func() (uint64, error) {
			return 100000, nil
		},
	).Times(1)
	_, err := a.GfSpListSwapOutEvents(context.Background(), &types.GfSpListSwapOutEventsRequest{
		BlockId: 1000001,
		SpId:    1,
	})
	assert.NotNil(t, err)
}

func TestMetadataModularGfSpListSwapOutEvents_Fail3(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().GetLatestBlockNumber().DoAndReturn(
		func() (uint64, error) {
			return 0, ErrExceedRequest
		},
	).Times(1)
	_, err := a.GfSpListSwapOutEvents(context.Background(), &types.GfSpListSwapOutEventsRequest{
		BlockId: 1000001,
		SpId:    1,
	})
	assert.NotNil(t, err)
}

// The exit events are listed up to the requested block, or up to the latest block in the index.
func TestMetadataModularGfSpListSpExitEvents_UntilLatest(t *testing.T) {
	const requested, latest = uint64(999), uint64(100000)
	for untilLatest, last := range map[bool]uint64{false: requested, true: latest} {
		a := setup(t)
		m := bsdb.NewMockBSDB(gomock.NewController(t))
		a.baseApp.SetGfBsDB(m)
		m.EXPECT().GetLatestBlockNumber().Return(latest, nil)
		m.EXPECT().ListSpExitEvents(last, uint32(3)).Return(nil, nil, nil)

		res, err := a.GfSpListSpExitEvents(t.Context(), &types.GfSpListSpExitEventsRequest{BlockId: requested, SpId: 3, UntilLatest: untilLatest})
		require.NoError(t, err)
		require.Equal(t, last, res.GetLastBlockId())
	}
}

func TestMetadataModularGfSpListSpExitEvents_Success(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().GetLatestBlockNumber().DoAndReturn(
		func() (uint64, error) {
			return 100000, nil
		},
	).Times(1)
	big, _ := new(big.Int).SetString("123456789012345678901234567890", 10)
	m.EXPECT().ListSpExitEvents(gomock.Any(), gomock.Any()).DoAndReturn(
		func(blockID uint64, spID uint32) (*bsdb.EventStorageProviderExit, *bsdb.EventCompleteStorageProviderExit, error) {
			return &bsdb.EventStorageProviderExit{
					ID:                1,
					StorageProviderId: 1,
					OperatorAddress:   common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
					CreateAt:          0,
					CreateTxHash:      common.HexToHash("1"),
					CreateTime:        0,
				}, &bsdb.EventCompleteStorageProviderExit{
					ID:                1,
					StorageProviderId: 1,
					TotalDeposit:      (*common.Big)(big),
					OperatorAddress:   common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
					CreateAt:          1,
					CreateTxHash:      common.HexToHash("1"),
					CreateTime:        1,
				}, nil
		},
	).Times(1)
	res, err := a.GfSpListSpExitEvents(context.Background(), &types.GfSpListSpExitEventsRequest{
		BlockId: 999,
		SpId:    1,
	})
	assert.Nil(t, err)
	assert.NotNil(t, res.Events.Event)
}

func TestMetadataModularGfSpGfSpGfSpListSpExitEvents_Success2(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().GetLatestBlockNumber().DoAndReturn(
		func() (uint64, error) {
			return 100000, nil
		},
	).Times(1)
	m.EXPECT().ListSpExitEvents(gomock.Any(), gomock.Any()).DoAndReturn(
		func(blockID uint64, spID uint32) (*bsdb.EventStorageProviderExit, *bsdb.EventCompleteStorageProviderExit, error) {
			return &bsdb.EventStorageProviderExit{
				ID:                1,
				StorageProviderId: 1,
				OperatorAddress:   common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
				CreateAt:          0,
				CreateTxHash:      common.HexToHash("1"),
				CreateTime:        0,
			}, nil, nil
		},
	).Times(1)
	res, err := a.GfSpListSpExitEvents(context.Background(), &types.GfSpListSpExitEventsRequest{
		BlockId: 999,
		SpId:    1,
	})
	assert.Nil(t, err)
	assert.NotNil(t, res.Events.Event)
}

func TestMetadataModularGfSpListSpExitEvents_Fail(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().GetLatestBlockNumber().DoAndReturn(
		func() (uint64, error) {
			return 100000, nil
		},
	).Times(1)
	m.EXPECT().ListSpExitEvents(gomock.Any(), gomock.Any()).DoAndReturn(
		func(blockID uint64, spID uint32) (*bsdb.EventStorageProviderExit, *bsdb.EventCompleteStorageProviderExit, error) {
			return nil, nil, ErrExceedRequest
		},
	).Times(1)
	_, err := a.GfSpListSpExitEvents(context.Background(), &types.GfSpListSpExitEventsRequest{
		BlockId: 999,
		SpId:    1,
	})

	assert.NotNil(t, err)
}

func TestMetadataModularGfSpListSpExitEvents_Fail2(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().GetLatestBlockNumber().DoAndReturn(
		func() (uint64, error) {
			return 100000, nil
		},
	).Times(1)
	_, err := a.GfSpListSpExitEvents(context.Background(), &types.GfSpListSpExitEventsRequest{
		BlockId: 1000001,
		SpId:    1,
	})
	assert.NotNil(t, err)
}

func TestMetadataModularGfSpGfSpListSpExitEvents_Fail3(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().GetLatestBlockNumber().DoAndReturn(
		func() (uint64, error) {
			return 0, ErrExceedRequest
		},
	).Times(1)
	_, err := a.GfSpListSpExitEvents(context.Background(), &types.GfSpListSpExitEventsRequest{
		BlockId: 1000001,
		SpId:    1,
	})
	assert.NotNil(t, err)
}

func TestMetadataModularGfSpListCompleteMigrationBucketEvents_Success(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().GetLatestBlockNumber().DoAndReturn(
		func() (uint64, error) {
			return 100000, nil
		},
	).Times(1)
	m.EXPECT().ListCompleteMigrationBucket(gomock.Any(), gomock.Any()).DoAndReturn(
		func(spID uint32, filters ...func(*gorm.DB) *gorm.DB) ([]*bsdb.EventCompleteMigrationBucket, error) {
			return []*bsdb.EventCompleteMigrationBucket{
				&bsdb.EventCompleteMigrationBucket{
					ID:                         0,
					BucketID:                   common.HexToHash("1"),
					Operator:                   common.HexToAddress("0x11E0A11A7A01E2E757447B52FBD7152004AC699D"),
					BucketName:                 "",
					GlobalVirtualGroupFamilyId: 0,
					SrcPrimarySpId:             1,
					CreateAt:                   2,
					CreateTxHash:               common.HexToHash("1"),
					CreateTime:                 1798761600,
				},
				{BucketID: common.HexToHash("2"), SrcPrimarySpId: 1, CreateAt: 5, CreateTime: 1798761603},
			}, nil
		},
	).Times(1)
	res, err := a.GfSpListCompleteMigrationBucketEvents(context.Background(), &types.GfSpListCompleteMigrationBucketEventsRequest{
		BlockId: 999,
		SrcSpId: 1,
	})
	assert.Nil(t, err)
	assert.Equal(t, 2, len(res.CompleteEvents))
	assert.Equal(t, uint64(2), res.CompleteEvents[1].BucketId.Uint64())
	assert.Equal(t, []uint64{2, 5}, res.CompleteBlocks)
}

func TestMetadataModularGfSpListCompleteMigrationBucketEvents_Fail(t *testing.T) {
	a := setup(t)
	ctrl := gomock.NewController(t)
	m := bsdb.NewMockBSDB(ctrl)
	a.baseApp.SetGfBsDB(m)
	m.EXPECT().GetLatestBlockNumber().DoAndReturn(
		func() (uint64, error) {
			return 100000, nil
		},
	).Times(1)
	m.EXPECT().ListCompleteMigrationBucket(gomock.Any(), gomock.Any()).DoAndReturn(
		func(spID uint32, filters ...func(*gorm.DB) *gorm.DB) ([]*bsdb.EventCompleteMigrationBucket, error) {
			return nil, ErrExceedRequest
		},
	).Times(1)
	_, err := a.GfSpListCompleteMigrationBucketEvents(context.Background(), &types.GfSpListCompleteMigrationBucketEventsRequest{
		BlockId: 999,
		SrcSpId: 1,
	})
	assert.NotNil(t, err)
}

// The migration events are listed for the requested block, or up to the latest block in the index.
func TestMetadataModularMigrationEventsUntilLatest(t *testing.T) {
	const requested, latest = uint64(999), uint64(100000)
	for untilLatest, last := range map[bool]uint64{false: requested, true: latest} {
		t.Run(fmt.Sprintf("until latest %v", untilLatest), func(t *testing.T) {
			a := setup(t)
			m := bsdb.NewMockBSDB(gomock.NewController(t))
			a.baseApp.SetGfBsDB(m)
			m.EXPECT().GetLatestBlockNumber().Return(latest, nil).Times(2)
			blocks := func(filters []func(*gorm.DB) *gorm.DB) []any {
				db, err := gorm.Open(mysql.New(mysql.Config{DSN: "root@/db", SkipInitializeWithVersion: true}),
					&gorm.Config{DryRun: true, DisableAutomaticPing: true})
				require.NoError(t, err)
				return db.Table("events").Scopes(filters...).Find(&[]map[string]any{}).Statement.Vars
			}
			m.EXPECT().ListMigrateBucketEvents(uint32(3), gomock.Any()).DoAndReturn(
				func(_ uint32, filters ...func(*gorm.DB) *gorm.DB) ([]*bsdb.EventMigrationBucket, []*bsdb.EventCompleteMigrationBucket, []*bsdb.EventCancelMigrationBucket, []*bsdb.EventRejectMigrateBucket, error) {
					assert.Equal(t, []any{int64(last)}, blocks(filters))
					return nil, nil, nil, nil, nil
				})
			m.EXPECT().ListCompleteMigrationBucket(uint32(3), gomock.Any()).DoAndReturn(
				func(_ uint32, filters ...func(*gorm.DB) *gorm.DB) ([]*bsdb.EventCompleteMigrationBucket, error) {
					assert.Equal(t, []any{int64(requested), int64(last)}, blocks(filters))
					return nil, nil
				})

			events, err := a.GfSpListMigrateBucketEvents(t.Context(), &types.GfSpListMigrateBucketEventsRequest{BlockId: requested, SpId: 3, UntilLatest: untilLatest})
			require.NoError(t, err)
			assert.Equal(t, last, events.LastBlockId)
			completed, err := a.GfSpListCompleteMigrationBucketEvents(t.Context(), &types.GfSpListCompleteMigrationBucketEventsRequest{BlockId: requested, SrcSpId: 3, UntilLatest: untilLatest})
			require.NoError(t, err)
			assert.Equal(t, last, completed.LastBlockId)
		})
	}
}

// A migration to this SP is listed with the event that ended it, unless it is complete. That is the first cancel,
// reject or complete event of its bucket from the migration on: the bucket can migrate to other SPs after it.
func TestMetadataModularBucketMigrationEnds(t *testing.T) {
	const active, cancelled, rejected, completed = "active", "cancelled", "rejected", "completed"
	at := func(i int) *int { return &i }
	cases := []struct {
		name string
		// the blocks of the events of the bucket, in the order of the tables
		migrated, cancels, rejects, completes []int64
		// the place in migrated of the event whose migration is active at the end of the block that it shares with the end
		// of one; -1 if none of them is
		activeAt *int
		// the SP of each complete event, 3 if it is not set
		completedBy []uint32
		want        string
	}{
		{name: "no end", migrated: []int64{10}, want: active},
		{name: "cancelled", migrated: []int64{10}, cancels: []int64{20}, want: cancelled},
		{name: "rejected", migrated: []int64{10}, rejects: []int64{20}, want: rejected},
		{name: "completed", migrated: []int64{10}, completes: []int64{20}, want: completed},
		{name: "cancelled, and moved to another sp", migrated: []int64{10}, cancels: []int64{20}, completes: []int64{40}, want: cancelled},
		{name: "rejected, and moved to another sp", migrated: []int64{10}, rejects: []int64{20}, completes: []int64{40}, want: rejected},
		{name: "cancelled, and rejected by another sp", migrated: []int64{10}, cancels: []int64{20}, rejects: []int64{40}, want: cancelled},
		{name: "completed, and stayed when it was to move on", migrated: []int64{10}, completes: []int64{20}, cancels: []int64{40}, want: completed},
		{name: "cancelled, and started again", migrated: []int64{10, 30}, cancels: []int64{20}, want: active},
		{name: "cancelled, started again and completed", migrated: []int64{10, 30}, cancels: []int64{20}, completes: []int64{40}, want: completed},
		{name: "cancelled, started again and cancelled", migrated: []int64{30, 10}, cancels: []int64{40, 20}, want: cancelled},
		{name: "came to the source sp before", migrated: []int64{10}, completes: []int64{5}, want: active},
		{name: "came to the source sp before, and cancelled", migrated: []int64{10}, completes: []int64{5}, cancels: []int64{20}, want: cancelled},
		{name: "started and cancelled in one block", migrated: []int64{10}, cancels: []int64{10}, activeAt: at(-1), want: cancelled},
		{name: "came to the source sp in the block", migrated: []int64{10}, completes: []int64{10}, activeAt: at(0), want: active},
		{name: "came to the source sp in the block, and rejected", migrated: []int64{10}, completes: []int64{10}, rejects: []int64{20}, activeAt: at(0), want: rejected},
		{name: "cancelled and started again in one block", migrated: []int64{10, 30}, cancels: []int64{30}, activeAt: at(1), want: active},
		{name: "cancelled and started again in one block, then completed", migrated: []int64{30, 10}, cancels: []int64{30}, completes: []int64{40}, activeAt: at(0), want: completed},
		{name: "started twice in one block", migrated: []int64{30, 30}, cancels: []int64{30}, activeAt: at(1), want: active},
		{name: "started and rejected twice in one block", migrated: []int64{30, 30}, rejects: []int64{30, 30}, activeAt: at(-1), want: rejected},
		{name: "cancelled, and moved to another sp in one block", migrated: []int64{10}, cancels: []int64{20}, completes: []int64{20}, completedBy: []uint32{4}, want: cancelled},
		{name: "cancelled, and moved to two other sps in one block", migrated: []int64{10}, cancels: []int64{20}, completes: []int64{20, 20}, completedBy: []uint32{4, 5}, want: cancelled},
		{name: "rejected, and moved to another sp in one block", migrated: []int64{10}, rejects: []int64{20}, completes: []int64{20}, completedBy: []uint32{4}, want: rejected},
		{name: "completed, and stayed when it was to move on in one block", migrated: []int64{10}, completes: []int64{20}, cancels: []int64{20}, want: completed},
		{name: "came to the source sp, started and cancelled in one block", migrated: []int64{10}, completes: []int64{10}, completedBy: []uint32{4}, cancels: []int64{10}, activeAt: at(-1), want: cancelled},
		{name: "cancelled, moved to another sp and back in one block", migrated: []int64{10, 20}, cancels: []int64{20}, completes: []int64{20, 20}, completedBy: []uint32{4, 3}, activeAt: at(-1), want: completed},
		{name: "the same with the complete events in the other order", migrated: []int64{10, 20}, cancels: []int64{20}, completes: []int64{20, 20}, completedBy: []uint32{3, 4}, activeAt: at(-1), want: completed},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			bucket := common.HexToHash("7")
			var (
				migrated  []*bsdb.EventMigrationBucket
				cancels   []*bsdb.EventCancelMigrationBucket
				rejects   []*bsdb.EventRejectMigrateBucket
				completes []*bsdb.EventCompleteMigrationBucket
			)
			for i, block := range tt.migrated {
				migrated = append(migrated, &bsdb.EventMigrationBucket{ID: uint64(i + 1), BucketID: bucket, DstPrimarySpId: 3, CreateAt: block})
			}
			for _, block := range tt.cancels {
				cancels = append(cancels, &bsdb.EventCancelMigrationBucket{BucketID: bucket, CreateAt: block})
			}
			for _, block := range tt.rejects {
				rejects = append(rejects, &bsdb.EventRejectMigrateBucket{BucketID: bucket, CreateAt: block})
			}
			for i, block := range tt.completes {
				by := uint32(3)
				if tt.completedBy != nil {
					by = tt.completedBy[i]
				}
				completes = append(completes, &bsdb.EventCompleteMigrationBucket{BucketID: bucket, CreateAt: block, Operator: common.BigToAddress(big.NewInt(int64(by)))})
			}
			a := setup(t)
			m := bsdb.NewMockBSDB(gomock.NewController(t))
			a.baseApp.SetGfBsDB(m)
			chain := consensus.NewMockConsensus(gomock.NewController(t))
			a.baseApp.SetConsensus(chain)
			chain.EXPECT().QuerySPByID(gomock.Any(), uint32(3)).Return(
				&sptypes.StorageProvider{Id: 3, OperatorAddress: common.BigToAddress(big.NewInt(3)).String()}, nil).AnyTimes()
			m.EXPECT().GetLatestBlockNumber().Return(uint64(100), nil)
			m.EXPECT().ListMigrateBucketEvents(uint32(3), gomock.Any()).Return(migrated, completes, cancels, rejects, nil)
			m.EXPECT().ListMigrateBucketEvents(uint32(3)).Return(migrated, completes, cancels, rejects, nil)
			if tt.activeAt != nil {
				var activeEvent *bsdb.EventMigrationBucket
				if *tt.activeAt >= 0 {
					activeEvent = migrated[*tt.activeAt]
				}
				m.EXPECT().GetActiveBucketMigrationAt(bucket, slices.Max(tt.migrated)).Return(activeEvent, nil).Times(2)
			}

			listed, err := a.GfSpListMigrateBucketEvents(t.Context(), &types.GfSpListMigrateBucketEventsRequest{BlockId: 1, SpId: 3, UntilLatest: true})
			require.NoError(t, err)
			got := completed
			for _, events := range listed.Events {
				require.Equal(t, uint64(7), events.Event.BucketId.Uint64())
				require.Equal(t, uint64(slices.Max(tt.migrated)), events.BlockId)
				require.Nil(t, events.CompleteEvent)
				require.False(t, events.CancelEvent != nil && events.RejectEvent != nil)
				switch {
				case events.CancelEvent != nil:
					got = cancelled
				case events.RejectEvent != nil:
					got = rejected
				default:
					got = active
				}
			}
			assert.Equal(t, tt.want, got)

			number, err := a.GfSpGetSPMigratingBucketNumber(t.Context(), &types.GfSpGetSPMigratingBucketNumberRequest{SpId: 3})
			require.NoError(t, err)
			assert.Equal(t, tt.want == active, number.Count == 1)
		})
	}

	t.Run("the index does not answer", func(t *testing.T) {
		a := setup(t)
		m := bsdb.NewMockBSDB(gomock.NewController(t))
		a.baseApp.SetGfBsDB(m)
		migrated := []*bsdb.EventMigrationBucket{{ID: 1, CreateAt: 10}}
		cancels := []*bsdb.EventCancelMigrationBucket{{CreateAt: 10}}
		m.EXPECT().GetLatestBlockNumber().Return(uint64(100), nil)
		m.EXPECT().ListMigrateBucketEvents(uint32(3), gomock.Any()).Return(migrated, nil, cancels, nil, nil)
		m.EXPECT().ListMigrateBucketEvents(uint32(3)).Return(migrated, nil, cancels, nil, nil)
		m.EXPECT().GetActiveBucketMigrationAt(gomock.Any(), int64(10)).Return(nil, mockErr).Times(2)

		_, err := a.GfSpListMigrateBucketEvents(t.Context(), &types.GfSpListMigrateBucketEventsRequest{BlockId: 1, SpId: 3})
		require.ErrorIs(t, err, mockErr)
		_, err = a.GfSpGetSPMigratingBucketNumber(t.Context(), &types.GfSpGetSPMigratingBucketNumberRequest{SpId: 3})
		require.ErrorIs(t, err, mockErr)
	})

	t.Run("the chain does not answer for the sp of the migration", func(t *testing.T) {
		a := setup(t)
		m := bsdb.NewMockBSDB(gomock.NewController(t))
		a.baseApp.SetGfBsDB(m)
		migrated := []*bsdb.EventMigrationBucket{{ID: 1, CreateAt: 10}}
		completes := []*bsdb.EventCompleteMigrationBucket{{CreateAt: 20}}
		cancels := []*bsdb.EventCancelMigrationBucket{{CreateAt: 20}}
		m.EXPECT().GetLatestBlockNumber().Return(uint64(100), nil)
		m.EXPECT().ListMigrateBucketEvents(uint32(3), gomock.Any()).Return(migrated, completes, cancels, nil, nil)
		chain := consensus.NewMockConsensus(gomock.NewController(t))
		a.baseApp.SetConsensus(chain)
		chain.EXPECT().QuerySPByID(gomock.Any(), gomock.Any()).Return(nil, mockErr)

		_, err := a.GfSpListMigrateBucketEvents(t.Context(), &types.GfSpListMigrateBucketEventsRequest{BlockId: 1, SpId: 3})
		require.ErrorIs(t, err, mockErr)
	})
}
