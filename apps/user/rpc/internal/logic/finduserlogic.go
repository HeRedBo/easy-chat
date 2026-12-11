package logic

import (
	"context"

	"github.com/HeRedBo/easy-chat/apps/user/models"
	"github.com/HeRedBo/easy-chat/apps/user/rpc/internal/svc"
	"github.com/HeRedBo/easy-chat/apps/user/rpc/user"
	"github.com/jinzhu/copier"
	"github.com/zeromicro/go-zero/core/logx"
)

type FindUserLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
	logx.Logger
}

func NewFindUserLogic(ctx context.Context, svcCtx *svc.ServiceContext) *FindUserLogic {
	return &FindUserLogic{
		ctx:    ctx,
		svcCtx: svcCtx,
		Logger: logx.WithContext(ctx),
	}
}

var hint int

func (l *FindUserLogic) FindUser(in *user.FindUserReq) (*user.FindUserResp, error) {
	// todo: add your logic here and delete this line
	var (
		userEntitys []*models.Users
		err         error
	)

	if in.Phone != "" {
		userEntity, err := l.svcCtx.UsersModel.FindByPhone(l.ctx, in.Phone)
		if err == nil {
			userEntitys = append(userEntitys, userEntity)
		}
	} else if in.Name != "" {
		userEntitys, err = l.svcCtx.UsersModel.ListByName(l.ctx, in.Name)
	} else if len(in.Ids) > 0 {
		userEntitys, err = l.svcCtx.UsersModel.ListByIds(l.ctx, in.Ids)
	}

	if err != nil {
		return nil, err
	}

	var resp []*user.UserEntity
	err = copier.Copy(&resp, &userEntitys)
	if err != nil {
		return nil, err
	}
	//hint++
	//dump.P("find user -----", hint)

	return &user.FindUserResp{
		User: resp,
	}, nil
	//errors.WithStack(xerr.New(int(codes.DeadlineExceeded), "测试"))

	// return &user.FindUserResp{}, nil
}
